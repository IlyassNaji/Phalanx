package server

import "testing"

// Stealth is a persisted preference, not an action: toggling it only updates the
// stored state and survives a reload, so the next CTF task can read it.
func TestCTFStealthPersists(t *testing.T) {
	dir := t.TempDir()

	m := newCTFManager(dir, nil)
	if m.snapshot().Stealth {
		t.Fatal("stealth should default to off")
	}

	st, err := m.setStealth(true)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Stealth {
		t.Fatal("setStealth(true) did not report stealth on")
	}

	// A fresh manager over the same directory loads the persisted preference.
	if reloaded := newCTFManager(dir, nil).snapshot(); !reloaded.Stealth {
		t.Fatal("stealth was not persisted across a reload")
	}

	if st, err := m.setStealth(false); err != nil || st.Stealth {
		t.Fatalf("setStealth(false) err=%v stealth=%v, want off", err, st.Stealth)
	}
	if reloaded := newCTFManager(dir, nil).snapshot(); reloaded.Stealth {
		t.Fatal("stealth off was not persisted across a reload")
	}
}
