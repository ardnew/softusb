//go:build linux && (amd64 || arm64)

// Package gadget explicitly stages a caller-owned configfs gadget and
// FunctionFS mount. The caller exclusively owns its namespace and serializes
// deployment operations.
package gadget

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"unicode/utf8"
)

type Config struct {
	ConfigFSRoot, UDCClassRoot, MountRoot                           string
	Name, FunctionFSName, MountPoint                                string
	VendorID, ProductID, BCDDevice, BCDUSB                          uint16
	DeviceClass, DeviceSubClass, DeviceProtocol, ConfigurationValue uint8
	Manufacturer, Product, Serial, Configuration                    string
	// Power and speed describe the parent gadget, not the stripped function
	// image.
	MaxPowerMA uint16
	Attributes uint8
	HighSpeed  bool
}
type Deployment struct {
	cfg                                     Config
	gadget, config, function, link, mount   string
	ids                                     map[string]identity
	removal                                 []string
	created, mounted, linked, bound, closed bool
	boundName                               string
	mountedID                               uint64
	mountFn                                 func(string, string, string, uintptr, string) error
	unmountFn                               func(string, int) error
	writeFn                                 func(string, string) error
	// These syscall boundaries allow isolated native-filesystem models in
	// tests.
	checkFS func(string) error
	mkdirFn func(string, os.FileMode) error
}
type identity struct{ dev, ino uint64 }

var (
	validName = regexp.MustCompile("^[A-Za-z0-9_.-]{1,48}$")
	validUDC  = regexp.MustCompile("^[A-Za-z0-9_.:-]{1,128}$")
)

func nameOK(
	s string,
) bool {
	return s != "." && s != ".." && validName.MatchString(s)
}

func validate(c Config) error {
	if !nameOK(c.Name) || !nameOK(c.FunctionFSName) ||
		len(c.FunctionFSName) > 35 {
		return errors.New("invalid gadget or FunctionFS instance name")
	}
	for _, p := range []string{c.ConfigFSRoot, c.UDCClassRoot, c.MountRoot, c.MountPoint} {
		if !filepath.IsAbs(p) || filepath.Clean(p) != p ||
			strings.ContainsAny(p, "\x00\n\r") {
			return errors.New("paths must be clean absolute paths")
		}
	}
	if !under(c.MountRoot, c.MountPoint) ||
		filepath.Dir(c.MountPoint) != c.MountRoot {
		return errors.New(
			"mount point must be a direct child of the existing mount root",
		)
	}
	if c.VendorID == 0 || c.ProductID == 0 || c.ConfigurationValue == 0 ||
		c.BCDUSB != 0x0200 {
		return errors.New(
			"nonzero USB IDs/configuration and USB 2.00 are required",
		)
	}
	for n := c.BCDDevice; n != 0; n >>= 4 {
		if n&15 > 9 {
			return errors.New("invalid BCD device revision")
		}
	}
	if c.MaxPowerMA > 500 || c.Attributes&0x80 == 0 || c.Attributes&0x1f != 0 {
		return errors.New("invalid USB 2 configuration power attributes")
	}
	for _, s := range []string{c.Manufacturer, c.Product, c.Serial, c.Configuration} {
		if !utf8.ValidString(s) || strings.ContainsAny(s, "\x00\n\r") {
			return errors.New("invalid USB string")
		}
		units := 0
		for _, r := range s {
			units++
			if r > 0xffff {
				units++
			}
		}
		if units > 126 {
			return errors.New("USB string exceeds descriptor capacity")
		}
	}
	return nil
}

func under(root, path string) bool {
	rel, e := filepath.Rel(root, path)
	return e == nil && rel != "." && rel != ".." &&
		!strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func id(p string) (identity, error) {
	st, e := os.Lstat(p)
	if e != nil {
		return identity{}, e
	}
	s, ok := st.Sys().(*syscall.Stat_t)
	if !ok {
		return identity{}, syscall.ENOSYS
	}
	return identity{uint64(s.Dev), s.Ino}, nil
}

func (d *Deployment) remember(p string) error {
	i, e := id(p)
	if e == nil {
		d.ids[p] = i
	}
	return e
}

func (d *Deployment) same(p string) bool {
	want, ok := d.ids[p]
	if !ok {
		return false
	}
	got, e := id(p)
	return e == nil && want == got
}

func noSymlinkParents(path string) error {
	for p := path; ; p = filepath.Dir(p) {
		st, e := os.Lstat(p)
		if e != nil {
			return e
		}
		if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
			return fmt.Errorf(
				"directory path contains a symlink or non-directory: %s",
				p,
			)
		}
		if p == "/" {
			return nil
		}
	}
}

func configFS(path string) error {
	if e := noSymlinkParents(path); e != nil {
		return e
	}
	var st syscall.Statfs_t
	if e := syscall.Statfs(path, &st); e != nil {
		return e
	}
	if st.Type != 0x62656570 {
		return fmt.Errorf("existing configfs root required: %w", syscall.ENODEV)
	}
	return nil
}

func (d *Deployment) mkdirOwned(p string) error {
	mkdir := d.mkdirFn
	if mkdir == nil {
		mkdir = os.Mkdir
	}
	if e := mkdir(p, 0o755); e != nil {
		return e
	}
	if e := d.remember(p); e != nil {
		return e
	}
	d.removal = append(d.removal, p)
	return nil
}

func (d *Deployment) autoGroup(p string) error {
	st, e := os.Lstat(p)
	if e != nil {
		return e
	}
	if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("native group missing: %s", p)
	}
	return d.remember(p)
}

func writeAttr(path, value string) error {
	// Even an empty configfs value needs one byte so the native store method
	// runs.
	f, e := os.OpenFile(path, os.O_WRONLY|os.O_TRUNC|syscall.O_NOFOLLOW, 0)
	if e != nil {
		return e
	}
	value += "\n"
	n, e := f.WriteString(value)
	if e == nil && n != len(value) {
		e = io.ErrShortWrite
	}
	return errors.Join(e, f.Close())
}

func (d *Deployment) writeAttribute(path, value string) error {
	if d.writeFn != nil {
		return d.writeFn(path, value)
	}
	return writeAttr(path, value)
}

// New validates without creating directories, mounting filesystems, or binding
// a controller.
func New(c Config) (*Deployment, error) {
	if e := validate(c); e != nil {
		return nil, e
	}
	base := filepath.Join(c.ConfigFSRoot, c.Name)
	return &Deployment{
		cfg:    c,
		gadget: base,
		config: filepath.Join(
			base,
			"configs",
			"c."+strconv.Itoa(int(c.ConfigurationValue)),
		),
		function:  filepath.Join(base, "functions", "ffs."+c.FunctionFSName),
		mount:     c.MountPoint,
		ids:       make(map[string]identity),
		mountFn:   syscall.Mount,
		unmountFn: syscall.Unmount,
	}, nil
}

// Create creates only a NEW gadget. Kernel-created default groups are observed,
// not recreated or removed. Partial failure retains only proven owned
// resources.
func (d *Deployment) Create() error {
	if d.closed || d.created {
		return errors.New("deployment already started or closed")
	}
	check := d.checkFS
	if check == nil {
		check = configFS
	}
	if e := check(d.cfg.ConfigFSRoot); e != nil {
		return e
	}
	if e := d.remember(d.cfg.ConfigFSRoot); e != nil {
		return e
	}
	if e := d.mkdirOwned(d.gadget); e != nil {
		return e
	}
	d.created = true
	rollback := func(e error) error { return errors.Join(e, d.Close()) }
	for _, group := range []string{"functions", "configs", "strings"} {
		if e := d.autoGroup(filepath.Join(d.gadget, group)); e != nil {
			return rollback(e)
		}
	}
	speed := "full-speed"
	if d.cfg.HighSpeed {
		speed = "high-speed"
	}
	attrs := []struct{ k, v string }{
		{"idVendor", fmt.Sprintf("0x%04x", d.cfg.VendorID)},
		{"idProduct", fmt.Sprintf("0x%04x", d.cfg.ProductID)},
		{"bcdDevice", fmt.Sprintf("0x%04x", d.cfg.BCDDevice)},
		{"bcdUSB", "0x0200"},
		{"bDeviceClass", strconv.Itoa(int(d.cfg.DeviceClass))},
		{"bDeviceSubClass", strconv.Itoa(int(d.cfg.DeviceSubClass))},
		{"bDeviceProtocol", strconv.Itoa(int(d.cfg.DeviceProtocol))},
		{"max_speed", speed},
	}
	for _, a := range attrs {
		if e := d.writeAttribute(filepath.Join(d.gadget, a.k), a.v); e != nil {
			return rollback(e)
		}
	}
	if e := d.mkdirOwned(d.config); e != nil {
		return rollback(e)
	}
	if e := d.autoGroup(filepath.Join(d.config, "strings")); e != nil {
		return rollback(e)
	}
	for _, p := range []string{filepath.Join(d.gadget, "strings", "0x409"), filepath.Join(d.config, "strings", "0x409"), d.function} {
		if e := d.mkdirOwned(p); e != nil {
			return rollback(e)
		}
	}
	attrs = []struct{ k, v string }{
		{
			filepath.Join(d.config, "MaxPower"),
			strconv.Itoa(int(d.cfg.MaxPowerMA)),
		},
		{
			filepath.Join(d.config, "bmAttributes"),
			fmt.Sprintf("0x%02x", d.cfg.Attributes),
		},
		{
			filepath.Join(d.config, "strings", "0x409", "configuration"),
			d.cfg.Configuration,
		},
		{
			filepath.Join(d.gadget, "strings", "0x409", "manufacturer"),
			d.cfg.Manufacturer,
		},
		{filepath.Join(d.gadget, "strings", "0x409", "product"), d.cfg.Product},
		{
			filepath.Join(d.gadget, "strings", "0x409", "serialnumber"),
			d.cfg.Serial,
		},
	}
	for _, a := range attrs {
		if e := d.writeAttribute(a.k, a.v); e != nil {
			return rollback(e)
		}
	}
	return nil
}
func (d *Deployment) FunctionFSPath() string { return d.mount }

// guard prevents replacing or adding composite members behind this owner.
// Kernel attribute files are not composite members and need not be removed.
func (d *Deployment) guard() error {
	for p := range d.ids {
		if p == d.mount && d.mounted {
			continue
		}
		if !d.same(p) {
			return fmt.Errorf("refusing replaced owned resource %s", p)
		}
	}
	groups := []struct {
		path    string
		allowed map[string]bool
	}{
		{
			filepath.Join(d.gadget, "functions"),
			map[string]bool{d.function: true},
		},
		{filepath.Join(d.gadget, "configs"), map[string]bool{d.config: true}},
		{
			d.config,
			map[string]bool{
				filepath.Join(d.config, "strings"): true,
				d.link:                             true,
			},
		},
		{
			filepath.Join(d.gadget, "strings"),
			map[string]bool{filepath.Join(d.gadget, "strings", "0x409"): true},
		},
		{
			filepath.Join(d.config, "strings"),
			map[string]bool{filepath.Join(d.config, "strings", "0x409"): true},
		},
	}
	for _, g := range groups {
		if _, tracked := d.ids[g.path]; !tracked {
			continue
		}
		entries, e := os.ReadDir(g.path)
		if e != nil {
			return e
		}
		for _, entry := range entries {
			p := filepath.Join(g.path, entry.Name())
			if (entry.IsDir() || entry.Type()&os.ModeSymlink != 0) &&
				!g.allowed[p] {
				return fmt.Errorf("refusing foreign composite member %s", p)
			}
		}
	}
	return nil
}

// Mount requires an existing caller-selected mount root. It never creates a
// global parent or reuses a preexisting mountpoint.
func (d *Deployment) Mount() error {
	if !d.created || d.closed || d.mounted {
		return errors.New("Create must succeed before Mount")
	}
	if e := d.guard(); e != nil {
		return e
	}
	if e := noSymlinkParents(d.cfg.MountRoot); e != nil {
		return e
	}
	if e := d.mkdirOwned(d.mount); e != nil {
		return e
	}
	if e := d.mountFn(
		d.cfg.FunctionFSName,
		d.mount,
		"functionfs",
		syscall.MS_NOSUID|syscall.MS_NODEV,
		"",
	); e != nil {
		return e
	}
	d.mounted = true
	mount, e := mountIdentity(d.mount)
	if e != nil {
		rollbackErr := d.unmountFn(d.mount, 0)
		d.mounted = rollbackErr != nil
		return errors.Join(e, rollbackErr)
	}
	d.mountedID = mount
	return nil
}
func (d *Deployment) checkMount() error {
	if !d.mounted || d.mountedID == 0 {
		return errors.New("no proven owned FunctionFS mount")
	}
	got, e := mountIdentity(d.mount)
	if e != nil {
		return e
	}
	if got != d.mountedID {
		return errors.New("refusing replaced FunctionFS mount")
	}
	return nil
}

// Link follows successful descriptor registration by [functionfs.Open].
func (d *Deployment) Link() error {
	if !d.mounted || d.closed || d.linked {
		return errors.New("Mount must succeed before Link")
	}
	if e := d.guard(); e != nil {
		return e
	}
	if e := d.checkMount(); e != nil {
		return e
	}
	link := filepath.Join(d.config, "ffs."+d.cfg.FunctionFSName)
	if e := os.Symlink(d.function, link); e != nil {
		return e
	}
	d.link = link
	d.linked = true
	return d.remember(link)
}

func (d *Deployment) checkReady() error {
	ready, err := os.ReadFile(filepath.Join(d.function, "ready"))
	// Older kernels only check descriptor registration at the UDC write.
	// A missing ready attribute falls back to that check.
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(ready)) != "1" {
		return errors.New(
			"FunctionFS descriptors must be registered before Bind",
		)
	}
	return nil
}

// Bind never selects a controller or releases an existing controller owner.
func (d *Deployment) Bind(name string) error {
	if !d.linked || d.closed || d.bound {
		return errors.New("Link must succeed before Bind")
	}
	if name == "." || name == ".." || !validUDC.MatchString(name) {
		return errors.New("invalid UDC name")
	}
	if e := d.guard(); e != nil {
		return e
	}
	if e := d.checkMount(); e != nil {
		return e
	}
	if e := d.checkReady(); e != nil {
		return e
	}
	if st, e := os.Stat(filepath.Join(d.cfg.UDCClassRoot, name)); e != nil {
		return e
	} else if !st.IsDir() {
		return syscall.ENODEV
	}
	entries, e := os.ReadDir(d.cfg.ConfigFSRoot)
	if e != nil {
		return e
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		value, e := os.ReadFile(
			filepath.Join(d.cfg.ConfigFSRoot, entry.Name(), "UDC"),
		)
		if e != nil {
			return e
		}
		if strings.TrimSpace(string(value)) == name {
			return fmt.Errorf("UDC already bound by %s", entry.Name())
		}
	}
	if e := d.writeAttribute(filepath.Join(d.gadget, "UDC"), name); e != nil {
		return e
	}
	d.bound = true
	d.boundName = name
	return nil
}

// Unbind leaves filesystem resources alive for FunctionFS event and I/O drain.
func (d *Deployment) Unbind() error {
	if !d.bound {
		return nil
	}
	if e := d.guard(); e != nil {
		return e
	}
	value, e := os.ReadFile(filepath.Join(d.gadget, "UDC"))
	if e != nil {
		return e
	}
	if strings.TrimSpace(string(value)) != d.boundName {
		return errors.New("refusing changed UDC binding")
	}
	if e := d.writeAttribute(filepath.Join(d.gadget, "UDC"), ""); e != nil {
		return e
	}
	d.bound = false
	d.boundName = ""
	return nil
}

// Close requires callers to close FunctionFS descriptors after Unbind. Native
// EBUSY is preserved; no lazy unmount or recursive deletion is performed.
func (d *Deployment) Close() error {
	if d.closed {
		return nil
	}
	if e := d.guard(); e != nil {
		return e
	}
	if e := d.Unbind(); e != nil {
		return e
	}
	if d.linked {
		if !d.same(d.link) {
			return errors.New("refusing replaced function link")
		}
		if e := os.Remove(d.link); e != nil {
			return e
		}
		delete(d.ids, d.link)
		d.linked = false
	}
	if d.mounted {
		if e := d.checkMount(); e != nil {
			return e
		}
		if e := d.unmountFn(d.mount, 0); e != nil {
			return e
		}
		d.mounted = false
		d.mountedID = 0
	}
	for len(d.removal) > 0 {
		i := len(d.removal) - 1
		p := d.removal[i]
		if !d.same(p) {
			return fmt.Errorf("refusing replaced owned resource %s", p)
		}
		if e := os.Remove(p); e != nil {
			return e
		}
		delete(d.ids, p)
		d.removal = d.removal[:i]
		// Native default groups disappear with their owning directory.
		for child := range d.ids {
			if under(p, child) {
				delete(d.ids, child)
			}
		}
	}
	d.created = false
	d.closed = true
	return nil
}
func mountInfoFields(line string) []string {
	return strings.Split(line, " ")
}

// Mount IDs distinguish stacked mounts even when inode/device identities match.
func mountIdentity(path string) (_ uint64, err error) {
	f, e := os.Open("/proc/self/mountinfo")
	if e != nil {
		return 0, e
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	scan := bufio.NewScanner(f)
	scan.Buffer(make([]byte, 4096), 1<<20)
	unescape := strings.NewReplacer(
		"\\134",
		"\\",
		"\\040",
		" ",
		"\\011",
		"\t",
		"\\012",
		"\n",
	)
	var found uint64
	for scan.Scan() {
		fields := mountInfoFields(scan.Text())
		if len(fields) < 10 {
			continue
		}
		if unescape.Replace(fields[4]) != path {
			continue
		}
		n, e := strconv.ParseUint(fields[0], 10, 64)
		if e != nil {
			return 0, e
		}
		if found != 0 {
			return 0, errors.New("stacked mountpoint is not exclusively owned")
		}
		found = n
	}
	if e := scan.Err(); e != nil {
		return 0, e
	}
	if found == 0 {
		return 0, errors.New("FunctionFS mount identity unavailable")
	}
	var fs syscall.Statfs_t
	if e := syscall.Statfs(path, &fs); e != nil {
		return 0, e
	}
	if uint64(fs.Type) != 0xa647361 {
		return 0, errors.New("mount is not FunctionFS")
	}
	return found, nil
}
