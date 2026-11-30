//go:build linux

package sandbox

import (
	"testing"

	"golang.org/x/sys/unix"
)

func TestLandlockWriteMaskPerABI(t *testing.T) {
	v1 := landlockWriteMask(1)
	v2 := landlockWriteMask(2)
	v3 := landlockWriteMask(3)

	if v1&unix.LANDLOCK_ACCESS_FS_WRITE_FILE == 0 {
		t.Error("write mask must always include WRITE_FILE")
	}
	for _, right := range []uint64{
		unix.LANDLOCK_ACCESS_FS_MAKE_DIR,
		unix.LANDLOCK_ACCESS_FS_REMOVE_DIR,
		unix.LANDLOCK_ACCESS_FS_REMOVE_FILE,
		unix.LANDLOCK_ACCESS_FS_MAKE_REG,
	} {
		if v1&right == 0 {
			t.Errorf("write mask must always include %#x", right)
		}
	}
	if v1&unix.LANDLOCK_ACCESS_FS_READ_FILE == 0 {
		t.Error("write mask must include the read mask")
	}
	if v1&unix.LANDLOCK_ACCESS_FS_REFER != 0 {
		t.Error("ABI v1 must not request REFER")
	}
	if v2&unix.LANDLOCK_ACCESS_FS_REFER == 0 {
		t.Error("ABI v2 must request REFER")
	}
	if v2&unix.LANDLOCK_ACCESS_FS_TRUNCATE != 0 {
		t.Error("ABI v2 must not request TRUNCATE")
	}
	if v3&unix.LANDLOCK_ACCESS_FS_TRUNCATE == 0 {
		t.Error("ABI v3 must request TRUNCATE")
	}
	forbiddenReadMask := uint64(
		unix.LANDLOCK_ACCESS_FS_WRITE_FILE |
			unix.LANDLOCK_ACCESS_FS_MAKE_REG |
			unix.LANDLOCK_ACCESS_FS_MAKE_DIR |
			unix.LANDLOCK_ACCESS_FS_REMOVE_FILE |
			unix.LANDLOCK_ACCESS_FS_REMOVE_DIR |
			unix.LANDLOCK_ACCESS_FS_MAKE_SYM |
			unix.LANDLOCK_ACCESS_FS_MAKE_CHAR |
			unix.LANDLOCK_ACCESS_FS_MAKE_SOCK |
			unix.LANDLOCK_ACCESS_FS_MAKE_FIFO |
			unix.LANDLOCK_ACCESS_FS_MAKE_BLOCK |
			unix.LANDLOCK_ACCESS_FS_REFER |
			unix.LANDLOCK_ACCESS_FS_TRUNCATE,
	)
	if landlockReadMask&forbiddenReadMask != 0 {
		t.Errorf("read mask %#x must exclude mutation and reparenting rights %#x", landlockReadMask, landlockReadMask&forbiddenReadMask)
	}
}

func TestLandlockABIOrUnavailable(t *testing.T) {
	abi, err := landlockABI()
	if !landlockAvailable() {
		if err == nil && abi > 0 {
			t.Fatalf("landlock unavailable but ABI query returned %d", abi)
		}
		t.Logf("landlock not available; unavailable path asserted")
		return
	}
	if err != nil || abi <= 0 {
		t.Fatalf("landlock present but ABI = (%d, %v), want >0", abi, err)
	}
	t.Logf("landlock ABI version %d", abi)
}
