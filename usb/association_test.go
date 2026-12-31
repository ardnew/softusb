package usb

import "testing"

func TestAssociationCanFollowAnUnrelatedFunction(t *testing.T) {
	image := []byte{
		9, 2, 61, 0, 4, 1, 0, 128, 50,
		8, 11, 0, 2, 2, 2, 1, 0,
		9, 4, 0, 0, 0, 2, 2, 1, 0, 9, 4, 1, 0, 0, 10, 0, 0, 0,
		8, 11, 2, 2, 2, 2, 1, 0,
		9, 4, 2, 0, 0, 2, 2, 1, 0, 9, 4, 3, 0, 0, 10, 0, 0, 0,
	}
	if c := ValidateGeneratedConfig(image, Full); c != OK {
		t.Fatalf("independent functions rejected: %v", c)
	}
	view, c := ParseConfig(image, Full)
	if c != OK {
		t.Fatal(c)
	}
	association, ok := view.ResolveIAD(3)
	if !ok || association.FirstInterface != 2 ||
		association.InterfaceCount != 2 {
		t.Fatal("second function was not resolved")
	}
	// The second association must precede its own interfaces, never refer back.
	image[35] = 0
	if c := ValidateGeneratedConfig(image, Full); c != Malformed {
		t.Fatalf("backward association accepted: %v", c)
	}
}
