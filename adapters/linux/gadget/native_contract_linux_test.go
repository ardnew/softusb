//go:build linux && (amd64 || arm64)

package gadget

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Model only the kernel-created directory/attribute boundary. The actual public
// Create path still performs the writes against disposable filesystem objects.
func TestCreateUsesKernelGroupsAndConfigurationValue(t *testing.T) {
	c := testConfig(t.TempDir())
	if e := os.Mkdir(c.ConfigFSRoot, 0o755); e != nil {
		t.Fatal(e)
	}
	d, e := New(c)
	if e != nil {
		t.Fatal(e)
	}
	d.checkFS = func(string) error { return nil }
	makeFiles := func(dir string, names ...string) error {
		for _, n := range names {
			if e := os.WriteFile(filepath.Join(dir, n), nil, 0o600); e != nil {
				return e
			}
		}
		return nil
	}
	d.mkdirFn = func(p string, m os.FileMode) error {
		if e := os.Mkdir(p, m); e != nil {
			return e
		}
		switch p {
		case d.gadget:
			for _, g := range []string{"configs", "functions", "strings"} {
				if e := os.Mkdir(filepath.Join(p, g), 0o755); e != nil {
					return e
				}
			}
			return makeFiles(
				p,
				"idVendor",
				"idProduct",
				"bcdDevice",
				"bcdUSB",
				"bDeviceClass",
				"bDeviceSubClass",
				"bDeviceProtocol",
				"max_speed",
				"UDC",
			)
		case d.config:
			if e := os.Mkdir(filepath.Join(p, "strings"), 0o755); e != nil {
				return e
			}
			return makeFiles(p, "MaxPower", "bmAttributes")
		case filepath.Join(d.gadget, "strings", "0x409"):
			return makeFiles(p, "manufacturer", "product", "serialnumber")
		case filepath.Join(d.config, "strings", "0x409"):
			return makeFiles(p, "configuration")
		}
		return nil
	}
	if e = d.Create(); e != nil {
		t.Fatal(e)
	}
	if _, e = os.Stat(filepath.Join(d.gadget, "configs", "c.1")); e != nil {
		t.Fatalf("wrong native configuration value namespace: %v", e)
	}
}

func TestNativeEmptyAttributeWriteIsNotZeroLengthNoOp(t *testing.T) {
	p := filepath.Join(t.TempDir(), "UDC")
	if e := os.WriteFile(p, []byte("owned-controller"), 0o600); e != nil {
		t.Fatal(e)
	}
	if e := writeAttr(p, ""); e != nil {
		t.Fatal(e)
	}
	value, e := os.ReadFile(p)
	if e != nil || string(value) != "\n" {
		t.Fatalf("native store would not run: %q %v", value, e)
	}
}

func TestDotNamesAreRejectedBeforeCreate(t *testing.T) {
	for _, name := range []string{".", ".."} {
		c := testConfig(t.TempDir())
		c.Name = name
		if _, e := New(c); e == nil {
			t.Fatalf("accepted namespace escape %q", name)
		}
	}
}

func TestCreateRejectsOrdinaryFilesystemWithoutMutation(t *testing.T) {
	c := testConfig(t.TempDir())
	if e := os.Mkdir(c.ConfigFSRoot, 0o755); e != nil {
		t.Fatal(e)
	}
	d, e := New(c)
	if e != nil {
		t.Fatal(e)
	}
	if e = d.Create(); e == nil {
		t.Fatal("created gadget outside configfs")
	}
	if _, e = os.Lstat(d.gadget); !os.IsNotExist(e) {
		t.Fatalf("failed native check mutated namespace: %v", e)
	}
}

func TestUnbindPreservesChangedControllerOwner(t *testing.T) {
	root := t.TempDir()
	g := filepath.Join(root, "gadget")
	if e := os.Mkdir(g, 0o755); e != nil {
		t.Fatal(e)
	}
	p := filepath.Join(g, "UDC")
	if e := os.WriteFile(p, []byte("foreign\n"), 0o600); e != nil {
		t.Fatal(e)
	}
	d := &Deployment{
		gadget:    g,
		bound:     true,
		boundName: "owned",
		ids:       make(map[string]identity),
	}
	if e := d.remember(g); e != nil {
		t.Fatal(e)
	}
	if e := d.Unbind(); e == nil {
		t.Fatal("unbound a changed controller owner")
	}
	value, e := os.ReadFile(p)
	if e != nil || strings.TrimSpace(string(value)) != "foreign" {
		t.Fatalf("changed foreign binding: %q %v", value, e)
	}
}
