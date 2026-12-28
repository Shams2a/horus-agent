package collect

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shams2a/horus-agent/internal/protocol"
)

const dpkgStatus = `Package: nginx
Status: install ok installed
Architecture: amd64
Version: 1.22.1-9
Description: serveur
 Version: piège dans la description

Package: libc6
Status: install ok installed
Architecture: amd64
Source: glibc (2.36-9+deb12u8)
Version: 2.36-9+deb12u8.1

Package: retire
Status: deinstall ok config-files
Version: 1.0
`

const elf = "\x7fELF"

func exe(t *testing.T, root, name, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, root, name, content)
	if err := os.Chmod(filepath.Join(root, name), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestSoftware(t *testing.T) {
	c, now := newTestCollector(t, map[string]string{
		"var/lib/dpkg/status":            dpkgStatus,
		"var/lib/dpkg/info/nginx.list":   "/.\n/usr/sbin/nginx\n",
		"var/lib/dpkg/info/agent.list":   "/opt/agent-paquet\n/opt/agent-paquet/run\n",
		"opt/outil/VERSION":              "v2.4.1\n",
		"srv/partage/photo.jpg":          "données",
		"usr/local/bin/notes.txt":        "texte",
		"usr/local/share/doc/readme.txt": "x",
	})
	exe(t, c.Root, "usr/sbin/nginx", elf)
	exe(t, c.Root, "opt/agent-paquet/run", elf)
	exe(t, c.Root, "opt/outil/bin/outil", elf)
	exe(t, c.Root, "opt/gradle-8.14.9/bin/gradle", "#!/bin/sh\n")
	exe(t, c.Root, "srv/partage/tableau.xlsx", "PK données marquées exécutables")
	exe(t, c.Root, "srv/appli/lancer.sh", "#!/bin/sh\n")
	exe(t, c.Root, "usr/local/bin/sauvegarde", "#!/bin/bash\n")
	exe(t, c.Root, "home/bob/serveur", elf)
	if err := os.Symlink("../../../opt/outil/bin/outil", filepath.Join(c.Root, "usr/local/bin/outil")); err != nil {
		t.Fatal(err)
	}
	c.Exec = func(_ context.Context, name string, args ...string) ([]byte, error) {
		if name != "systemctl" {
			t.Errorf("programme lancé : %s", name)
		}
		if args[0] == "list-units" {
			return []byte("nginx.service loaded active running Web\nbob.service loaded active running Bob\n"), nil
		}
		return []byte("ExecStart={ path=/usr/sbin/nginx ; argv[]=/usr/sbin/nginx --mdp=secret ; ignore_errors=no }\nId=nginx.service\nDescription=Web\n\n" +
			"ExecStart={ path=/home/bob/serveur ; argv[]=/home/bob/serveur }\nId=bob.service\nDescription=Bob\n"), nil
	}

	s := c.Software(context.Background())
	if len(s.Packages) != 2 || s.Packages[0].Name != "libc6" || s.Packages[1].Version != "1.22.1-9" {
		t.Fatalf("paquets = %+v", s.Packages)
	}
	if p := s.Packages[0]; p.Source != "glibc" || p.SourceVersion != "2.36-9+deb12u8" {
		t.Errorf("source = %+v", p)
	}
	if len(s.Services) != 2 || s.Services[0].Package != "" || s.Services[1].Package != "nginx" || s.Services[1].Path != "/usr/sbin/nginx" {
		t.Errorf("services = %+v", s.Services)
	}
	want := []protocol.SoftwareProgram{
		{Name: "serveur", Path: "/home/bob/serveur"},
		{Name: "gradle-8.14.9", Path: "/opt/gradle-8.14.9", Version: "8.14.9"},
		{Name: "outil", Path: "/opt/outil", Version: "2.4.1"},
		{Name: "appli", Path: "/srv/appli"},
		{Name: "sauvegarde", Path: "/usr/local/bin/sauvegarde"},
	}
	if len(s.Programs) != len(want) {
		t.Fatalf("programmes = %+v", s.Programs)
	}
	for i := range want {
		if s.Programs[i] != want[i] {
			t.Errorf("programme %d = %+v, attendu %+v", i, s.Programs[i], want[i])
		}
	}

	// Même contenu un jour plus tard : même empreinte.
	*now = now.Add(24 * time.Hour)
	if again := c.Software(context.Background()); again.Hash != s.Hash || len(s.Hash) != 64 {
		t.Errorf("empreinte = %s puis %s", s.Hash, again.Hash)
	}
	exe(t, c.Root, "usr/local/bin/nouveau", elf)
	if again := c.Software(context.Background()); again.Hash == s.Hash {
		t.Error("l'empreinte doit changer avec le contenu")
	}
}

func TestSoftwareWithoutDpkg(t *testing.T) {
	c, _ := newTestCollector(t, nil)
	exe(t, c.Root, "opt/outil/run", elf)
	s := c.Software(context.Background())
	if s.PackageManager != "" || len(s.Packages) != 0 || len(s.Programs) != 0 {
		t.Errorf("relevé sans dpkg = %+v", s)
	}
}

func TestParseVersion(t *testing.T) {
	for in, want := range map[string]string{
		"v1.2.3": "1.2.3", "go1.22.1\ntime 2024": "1.22.1", "2.0.0-rc.1": "2.0.0-rc.1",
		"(devel)": "", "mot de passe": "", "12": "",
	} {
		if got := parseVersion(in); got != want {
			t.Errorf("parseVersion(%q) = %q, attendu %q", in, got, want)
		}
	}
}

func TestClipKeepsValidUTF8(t *testing.T) {
	if got := clip(strings.Repeat("é", 200), 255); len(got) != 254 {
		t.Errorf("longueur = %d", len(got))
	}
}
