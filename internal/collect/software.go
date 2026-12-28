package collect

import (
	"bufio"
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/hex"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Shams2a/horus-agent/internal/protocol"
)

// Limites du relevé, sous celles de Network (1 Mio par envoi).
const (
	maxPackages = 5000
	maxServices = 500
	maxPrograms = 500
	maxText     = 255
	maxPath     = 1024
	// Entrées de dossier lues au plus sous /opt et /srv : un partage de
	// fichiers peut y contenir des millions de fichiers.
	maxVisited = 20000
	maxDepth   = 3
)

// Software relève les logiciels installés, sans droits root et sans lancer
// aucun d'eux (docs/protocole.md § 6 quater).
func (c *Collector) Software(ctx context.Context) *protocol.Software {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()

	s := protocol.SoftwareContent{
		Packages: []protocol.SoftwarePackage{},
		Programs: []protocol.SoftwareProgram{},
	}
	s.Services = c.runningServices(ctx)
	if packages, ok := c.dpkgPackages(); ok {
		s.PackageManager = protocol.PackageManagerDpkg
		s.Packages = packages
		wanted := map[string]bool{}
		for _, svc := range s.Services {
			for _, p := range c.aliases(svc.Path) {
				wanted[p] = true
			}
		}
		owners := c.dpkgOwners(wanted)
		for i, svc := range s.Services {
			s.Services[i].Package = c.owner(owners, svc.Path)
		}
		s.Programs = c.manualPrograms(ctx, owners, s.Services)
	}
	s.Packages, s.Truncated = limit(s.Packages, maxPackages, s.Truncated)
	s.Services, s.Truncated = limit(s.Services, maxServices, s.Truncated)
	s.Programs, s.Truncated = limit(s.Programs, maxPrograms, s.Truncated)

	raw, _ := json.Marshal(s)
	sum := sha256.Sum256(raw)
	return &protocol.Software{
		Hash:            hex.EncodeToString(sum[:]),
		CollectedAt:     c.Now().UTC().Truncate(time.Second),
		SoftwareContent: s,
	}
}

func limit[T any](list []T, n int, truncated bool) ([]T, bool) {
	if len(list) > n {
		return list[:n], true
	}
	return list, truncated
}

// clip borne un texte à n octets, sans couper un caractère.
func clip(s string, n int) string {
	s = strings.ToValidUTF8(s, "")
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// --- Paquets --------------------------------------------------------------

func (c *Collector) dpkgPackages() ([]protocol.SoftwarePackage, bool) {
	f, err := os.Open(c.path("var/lib/dpkg/status"))
	if err != nil {
		return nil, false
	}
	defer f.Close()
	out := []protocol.SoftwarePackage{}
	fields := map[string]string{}
	flush := func() {
		if strings.HasSuffix(fields["Status"], " installed") && fields["Package"] != "" {
			p := protocol.SoftwarePackage{
				Name:    clip(fields["Package"], maxText),
				Version: clip(fields["Version"], maxText),
				Arch:    clip(fields["Architecture"], maxText),
			}
			// « Source: glibc (2.36-9) » : la version n'y est que si elle diffère.
			name, version, _ := strings.Cut(fields["Source"], " ")
			if name != p.Name {
				p.Source = clip(name, maxText)
			}
			p.SourceVersion = clip(strings.Trim(version, "() "), maxText)
			out = append(out, p)
		}
		clear(fields)
	}
	r := bufio.NewReader(f)
	for {
		line, err := r.ReadString('\n')
		line = strings.TrimRight(line, "\n")
		if line == "" {
			flush()
		} else if line[0] != ' ' && line[0] != '\t' {
			key, value, _ := strings.Cut(line, ":")
			switch key {
			case "Package", "Version", "Architecture", "Source", "Status":
				fields[key] = strings.TrimSpace(value)
			}
		}
		if err != nil {
			flush()
			break
		}
	}
	slices.SortFunc(out, func(a, b protocol.SoftwarePackage) int {
		return strings.Compare(a.Name+"\x00"+a.Arch, b.Name+"\x00"+b.Arch)
	})
	return out, true
}

// Dossiers où l'on installe à la main.
var manualRoots = []string{"/opt", "/srv", "/usr/local"}

func underManualRoot(p string) bool {
	return slices.ContainsFunc(manualRoots, func(root string) bool {
		return strings.HasPrefix(p, root+"/")
	})
}

// dpkgOwners : paquet propriétaire des chemins utiles (ceux de `wanted` et
// ceux des dossiers d'installation manuelle). Le reste n'est pas gardé en
// mémoire : une machine a des centaines de milliers de fichiers.
func (c *Collector) dpkgOwners(wanted map[string]bool) map[string]string {
	owners := map[string]string{}
	lists, _ := filepath.Glob(c.path("var/lib/dpkg/info/*.list"))
	for _, list := range lists {
		name := strings.TrimSuffix(filepath.Base(list), ".list")
		name, _, _ = strings.Cut(name, ":")
		f, err := os.Open(list)
		if err != nil {
			continue
		}
		scanner := bufio.NewScanner(f)
		for scanner.Scan() {
			if p := scanner.Text(); wanted[p] || underManualRoot(p) {
				owners[p] = name
			}
		}
		f.Close()
	}
	return owners
}

// aliases : un même fichier peut être connu de dpkg sous /lib et du système
// sous /usr/lib (fusion de /usr), ou derrière un lien.
func (c *Collector) aliases(p string) []string {
	if p == "" {
		return nil
	}
	out := []string{p}
	if resolved := c.resolve(p); resolved != p {
		out = append(out, resolved)
	}
	for _, q := range slices.Clone(out) {
		if short, ok := strings.CutPrefix(q, "/usr"); ok {
			out = append(out, short)
		} else {
			out = append(out, "/usr"+q)
		}
	}
	return out
}

// resolve suit les liens de p, exprimé depuis la racine de la machine.
func (c *Collector) resolve(p string) string {
	real, err := filepath.EvalSymlinks(c.path(p))
	if err != nil {
		return p
	}
	root, err := filepath.EvalSymlinks(c.Root)
	if err != nil {
		return p
	}
	rel, err := filepath.Rel(root, real)
	if err != nil || strings.HasPrefix(rel, "..") {
		return p
	}
	return "/" + rel
}

func (c *Collector) owner(owners map[string]string, p string) string {
	for _, alias := range c.aliases(p) {
		if name := owners[alias]; name != "" {
			return name
		}
	}
	return ""
}

// --- Services actifs --------------------------------------------------------

func (c *Collector) runningServices(ctx context.Context) []protocol.SoftwareService {
	out := []protocol.SoftwareService{}
	raw, err := c.Exec(ctx, "systemctl", "list-units", "--type=service", "--state=running", "--plain", "--no-legend", "--no-pager")
	if err != nil {
		return out
	}
	names := parseFailedUnits(raw)
	if len(names) == 0 {
		return out
	}
	args := append([]string{"show", "--no-pager", "--property=Id,Description,ExecStart", "--"}, names...)
	raw, err = c.Exec(ctx, "systemctl", args...)
	if err != nil {
		return out
	}
	for _, block := range strings.Split(string(raw), "\n\n") {
		var s protocol.SoftwareService
		for _, line := range strings.Split(block, "\n") {
			key, value, _ := strings.Cut(line, "=")
			switch key {
			case "Id":
				s.Name = clip(value, maxText)
			case "Description":
				s.Description = clip(value, maxText)
			case "ExecStart":
				if s.Path == "" {
					s.Path = clip(execPath(value), maxPath)
				}
			}
		}
		if s.Name != "" {
			out = append(out, s)
		}
	}
	slices.SortFunc(out, func(a, b protocol.SoftwareService) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// execPath lit « { path=/usr/sbin/nginx ; argv[]=… } ». Les arguments sont
// laissés de côté : ils peuvent contenir un mot de passe.
func execPath(value string) string {
	_, rest, ok := strings.Cut(value, "path=")
	if !ok {
		return ""
	}
	p, _, _ := strings.Cut(rest, " ;")
	return p
}

// --- Programmes installés à la main ------------------------------------------

// Sous-dossiers standards de /usr/local. Ceux de programmes sont lus fichier
// par fichier, les autres ne contiennent pas de programme à lister.
var (
	localBins     = []string{"/usr/local/bin", "/usr/local/sbin", "/usr/local/games"}
	localStandard = []string{"bin", "sbin", "games", "etc", "include", "lib", "lib64", "libexec", "man", "share", "src"}
)

func (c *Collector) manualPrograms(ctx context.Context, owners map[string]string, services []protocol.SoftwareService) []protocol.SoftwareProgram {
	found := map[string]protocol.SoftwareProgram{}
	add := func(p, version string) {
		if len(p) > maxPath || !utf8.ValidString(p) {
			return
		}
		found[p] = protocol.SoftwareProgram{Name: clip(path.Base(p), maxText), Path: p, Version: clip(version, maxText)}
	}
	visited := 0

	// Un dossier (/opt/mon-outil) compte pour un programme, s'il contient au
	// moins un exécutable : /srv sert aussi à ranger des données.
	for _, root := range []string{"/opt", "/srv", "/usr/local"} {
		for _, e := range c.entries(root) {
			p := path.Join(root, e.Name())
			if root == "/usr/local" && slices.Contains(localStandard, e.Name()) || c.owner(owners, p) != "" {
				continue
			}
			switch {
			case e.IsDir():
				if c.hasProgram(ctx, p, 1, &visited) {
					add(p, c.dirVersion(p))
				}
			case c.isProgram(p):
				add(p, c.fileVersion(p))
			}
		}
	}

	covered := func(p string) bool {
		for dir := p; dir != "/" && dir != "."; dir = path.Dir(dir) {
			if _, ok := found[dir]; ok {
				return true
			}
		}
		return false
	}
	// Un lien de /usr/local/bin vers /opt/mon-outil ne fait pas un second
	// programme, un lien vers un fichier de paquet non plus.
	extra := func(p string) {
		if p == "" || covered(p) || c.owner(owners, p) != "" {
			return
		}
		if target := c.resolve(p); covered(target) || !c.isProgram(p) {
			return
		}
		add(p, c.fileVersion(p))
	}
	for _, dir := range localBins {
		for _, e := range c.entries(dir) {
			if !e.IsDir() {
				extra(path.Join(dir, e.Name()))
			}
		}
	}
	for _, s := range services {
		extra(s.Path)
	}

	out := make([]protocol.SoftwareProgram, 0, len(found))
	for _, p := range found {
		out = append(out, p)
	}
	slices.SortFunc(out, func(a, b protocol.SoftwareProgram) int { return strings.Compare(a.Path, b.Path) })
	return out
}

func (c *Collector) entries(dir string) []fs.DirEntry {
	entries, _ := os.ReadDir(c.path(dir))
	return entries
}

// hasProgram cherche un exécutable dans un dossier, sans suivre les liens.
func (c *Collector) hasProgram(ctx context.Context, dir string, depth int, visited *int) bool {
	var dirs []string
	for _, e := range c.entries(dir) {
		if *visited++; *visited > maxVisited || ctx.Err() != nil {
			return false
		}
		p := path.Join(dir, e.Name())
		if e.IsDir() {
			dirs = append(dirs, p)
		} else if e.Type().IsRegular() && c.isProgram(p) {
			return true
		}
	}
	if depth >= maxDepth {
		return false
	}
	return slices.ContainsFunc(dirs, func(p string) bool { return c.hasProgram(ctx, p, depth+1, visited) })
}

// isProgram : fichier exécutable qui commence comme un binaire ou un script.
// Le bit d'exécution ne suffit pas : un partage réseau le met partout.
func (c *Collector) isProgram(p string) bool {
	info, err := os.Stat(c.path(p))
	if err != nil || !info.Mode().IsRegular() || info.Mode()&0o111 == 0 {
		return false
	}
	head := c.head(p, 4)
	return head == "\x7fELF" || strings.HasPrefix(head, "#!")
}

func (c *Collector) head(p string, n int64) string {
	f, err := os.Open(c.path(p))
	if err != nil {
		return ""
	}
	defer f.Close()
	raw, _ := io.ReadAll(io.LimitReader(f, n))
	return string(raw)
}

// versionText : « 1.2.3 », « v1.2.3-rc1 », « go1.22.1 »…
var versionText = regexp.MustCompile(`^(?:v|go)?(\d+(?:\.\d+)+[0-9A-Za-z.+~-]*)$`)

func parseVersion(s string) string {
	first, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	if m := versionText.FindStringSubmatch(strings.TrimSpace(first)); m != nil {
		return m[1]
	}
	return ""
}

// nameVersion : « gradle-8.14.9 ».
var nameVersion = regexp.MustCompile(`[-_]v?(\d+(?:\.\d+)+)$`)

// dirVersion lit la version dans un fichier VERSION ou package.json à la
// racine du dossier, sinon dans le nom du dossier ou le binaire qui le porte.
func (c *Collector) dirVersion(dir string) string {
	for _, name := range []string{"VERSION", "version", "version.txt"} {
		if v := c.textVersion(path.Join(dir, name)); v != "" {
			return v
		}
	}
	if p := path.Join(dir, "package.json"); c.regular(p) {
		var manifest struct {
			Version string `json:"version"`
		}
		if json.Unmarshal([]byte(c.head(p, 1<<20)), &manifest) == nil {
			if v := parseVersion(manifest.Version); v != "" {
				return v
			}
		}
	}
	base := path.Base(dir)
	if m := nameVersion.FindStringSubmatch(base); m != nil {
		return m[1]
	}
	for _, p := range []string{path.Join(dir, base), path.Join(dir, "bin", base)} {
		if v := c.fileVersion(p); v != "" {
			return v
		}
	}
	return ""
}

func (c *Collector) regular(p string) bool {
	info, err := os.Stat(c.path(p))
	return err == nil && info.Mode().IsRegular()
}

func (c *Collector) textVersion(p string) string {
	if !c.regular(p) {
		return ""
	}
	return parseVersion(c.head(p, 128))
}

// fileVersion lit la version qu'un programme Go porte dans son binaire.
func (c *Collector) fileVersion(p string) (version string) {
	if !c.regular(p) {
		return ""
	}
	// Fichier quelconque de la machine : un binaire mal formé ne doit pas
	// arrêter l'agent.
	defer func() {
		if recover() != nil {
			version = ""
		}
	}()
	info, err := buildinfo.ReadFile(c.path(p))
	if err != nil {
		return ""
	}
	// Version calculée depuis un commit : « v0.0.0-2024… » n'apprend rien.
	if v := parseVersion(info.Main.Version); !strings.HasPrefix(v, "0.0.0-") {
		return v
	}
	return ""
}
