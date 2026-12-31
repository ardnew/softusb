//go:build linux && (amd64 || arm64)

package gadget

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testConfig(root string) Config {
	return Config{
		ConfigFSRoot:       filepath.Join(root, "configfs"),
		UDCClassRoot:       filepath.Join(root, "udc"),
		MountRoot:          filepath.Join(root, "mounts"),
		Name:               "owned",
		FunctionFSName:     "data",
		MountPoint:         filepath.Join(root, "mounts", "data"),
		VendorID:           0x1209,
		ProductID:          1,
		BCDUSB:             0x0200,
		ConfigurationValue: 1,
		Attributes:         0x80,
		MaxPowerMA:         100,
		Manufacturer:       "maker",
		Product:            "product",
		Serial:             "serial",
		Configuration:      "config",
	}
}

func TestNewValidatesWithoutMutation(t *testing.T) {
	root := t.TempDir()
	c := testConfig(root)
	if _, err := New(c); err != nil {
		t.Fatal(err)
	}
	c.Name = "../foreign"
	if _, err := New(c); err == nil {
		t.Fatal("accepted path traversal")
	}
	c = testConfig(root)
	c.MountPoint = filepath.Join(root, "outside")
	if _, err := New(c); err == nil {
		t.Fatal("accepted mount outside selected root")
	}
}

func TestStagesEnforceOrdering(t *testing.T) {
	d, err := New(testConfig(t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	if err = d.Link(); err == nil {
		t.Fatal("Link succeeded before Mount")
	}
	if err = d.Bind("udc0"); err == nil {
		t.Fatal("Bind succeeded before Link")
	}
}

func TestBindReadinessAttribute(t *testing.T) {
	d := Deployment{function: t.TempDir()}
	path := filepath.Join(d.function, "ready")
	if err := d.checkReady(); err != nil {
		t.Fatalf("missing attribute should defer to the kernel: %v", err)
	}
	for _, tc := range []struct {
		value string
		ready bool
	}{{"0\n", false}, {"1\n", true}} {
		if err := os.WriteFile(path, []byte(tc.value), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := d.checkReady(); (err == nil) != tc.ready {
			t.Errorf("ready=%q: %v", tc.value, err)
		}
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := d.checkReady(); err == nil {
		t.Fatal("ignored an unexpected readiness read error")
	}
}

func TestCloseRefusesForeignCompositeMember(t *testing.T) {
	root := t.TempDir()
	g := filepath.Join(root, "gadget")
	functions := filepath.Join(g, "functions")
	config := filepath.Join(g, "configs", "1.0")
	for _, p := range []string{functions, config} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(
		filepath.Join(g, "UDC"),
		[]byte("udc0"),
		0o600,
	); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(
		filepath.Join(functions, "foreign.0"),
		0o755,
	); err != nil {
		t.Fatal(err)
	}
	d := &Deployment{
		gadget:  g,
		config:  config,
		created: true,
		bound:   true,
		ids:     map[string]identity{},
	}
	for _, p := range []string{g, functions, config} {
		if err := d.remember(p); err != nil {
			t.Fatal(err)
		}
	}
	err := d.Close()
	if err == nil || !strings.Contains(err.Error(), "foreign") {
		t.Fatalf("Close error=%v", err)
	}
	b, err := os.ReadFile(filepath.Join(g, "UDC"))
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != "udc0" {
		t.Fatalf("unbound unrelated gadget: %q", b)
	}
}

func TestOwnerIdentityDetectsReplacement(t *testing.T) {
	p := filepath.Join(t.TempDir(), "resource")
	if err := os.Mkdir(p, 0o755); err != nil {
		t.Fatal(err)
	}
	d := &Deployment{ids: map[string]identity{}}
	if err := d.remember(p); err != nil {
		t.Fatal(err)
	}
	if !d.same(p) {
		t.Fatal("lost owned identity")
	}
	old := p + ".old"
	if err := os.Rename(p, old); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(p, 0o755); err != nil {
		t.Fatal(err)
	}
	if d.same(p) {
		t.Fatal("accepted replacement identity")
	}
}

func TestUnbindClearsOnlyOwnedUDC(t *testing.T) {
	root := t.TempDir()
	g := filepath.Join(root, "gadget")
	function := filepath.Join(g, "functions", "ffs.data")
	config := filepath.Join(g, "configs", "1.0")
	for _, p := range []string{function, config} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	udcPath := filepath.Join(g, "UDC")
	if err := os.WriteFile(udcPath, []byte("udc0"), 0o600); err != nil {
		t.Fatal(err)
	}
	d := &Deployment{
		gadget:    g,
		function:  function,
		config:    config,
		bound:     true,
		boundName: "udc0",
		ids:       map[string]identity{},
	}
	for _, p := range []string{g, function} {
		if err := d.remember(p); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.Unbind(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(udcPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(b)) != "" {
		t.Fatalf("UDC remains bound: %q", b)
	}
	if err := d.Unbind(); err != nil {
		t.Fatalf("idempotent unbind: %v", err)
	}
}
func TestMountInfoFieldsPreserveNonbreakingSpace(t *testing.T) {
	path := "/mnt/function\u00a0fs"
	fields := mountInfoFields("42 1 0:1 / " + path + " rw - functionfs none rw")
	if len(fields) != 10 || fields[4] != path {
		t.Fatalf("mountinfo fields split Unicode whitespace: %#v", fields)
	}
}

func TestMountIdentityFailureRollsBackMount(t *testing.T) {
	root := t.TempDir()
	config := testConfig(root)
	if err := os.MkdirAll(config.MountRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	d, err := New(config)
	if err != nil {
		t.Fatal(err)
	}
	d.created = true
	mountCalls, unmountCalls := 0, 0
	d.mountFn = func(string, string, string, uintptr, string) error {
		mountCalls++
		return nil
	}
	d.unmountFn = func(string, int) error {
		unmountCalls++
		return nil
	}
	if err := d.Mount(); err == nil {
		t.Fatal("Mount succeeded without a discoverable mount identity")
	}
	if mountCalls != 1 || unmountCalls != 1 || d.mounted {
		t.Fatalf("mount rollback: mounts=%d unmounts=%d mounted=%v",
			mountCalls, unmountCalls, d.mounted)
	}
}
