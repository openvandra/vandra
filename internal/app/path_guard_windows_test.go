package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestPathGuardWindowsFilesystem(t *testing.T) {
	a := guardApp(t, `{"paths":["~/Long Private Folder"]}`)
	p := guardWrite(t, a.Home, "Long Private Folder/notes.txt", "fixture")
	guardRead(t, a, strings.ToUpper(p), "forbidden")
	guardRead(t, a, `\\?\`+p, "forbidden")
	a.Home = `\\?\` + a.Home
	guardRead(t, a, guardWrite(t, a.Home, "normal.txt", "ok")[4:], "")
	t.Run("short-name", func(t *testing.T) {
		long, err := windows.UTF16PtrFromString(filepath.Dir(p))
		if err != nil {
			t.Fatal(err)
		}
		buf := make([]uint16, 32768)
		n, err := windows.GetShortPathName(long, &buf[0], uint32(len(buf)))
		if err != nil || n == 0 || n >= uint32(len(buf)) {
			t.Skipf("short names unavailable: %v", err)
		}
		short := windows.UTF16ToString(buf[:n])
		if strings.EqualFold(filepath.Base(short), filepath.Base(filepath.Dir(p))) {
			t.Skip("short names disabled")
		}
		guardRead(t, a, filepath.Join(short, "notes.txt"), "forbidden")
	})
	t.Run("long-name", func(t *testing.T) {
		deep := filepath.Join(strings.Repeat("d", 120), strings.Repeat("e", 120), strings.Repeat("f", 40))
		guardRead(t, a, guardWrite(t, a.Home, filepath.Join("work", deep), "ok"), "")
		guardRead(t, a, guardWrite(t, a.Home, filepath.Join("Long Private Folder", deep), "fixture"), "forbidden")
	})
	t.Run("hard-link", func(t *testing.T) {
		guardRead(t, a, guardHardLink(t, p, filepath.Join(a.Home, "work", "copy.txt")), "forbidden")
		ok := guardWrite(t, a.Home, "work/one.txt", "ok")
		guardRead(t, a, guardHardLink(t, ok, filepath.Join(a.Home, "work", "two.txt")), "")
	})
	t.Run("own-share", func(t *testing.T) {
		volume := filepath.VolumeName(p)
		for _, host := range append(hostNames(), "127.0.0.1", "127.0.0.2", "localhost") {
			guardRead(t, a, `\\`+host+`\`+volume[:1]+`$`+p[len(volume):], "forbidden")
		}
	})
}

// A rule under what is a file names nothing there.
func TestPathGuardWindowsRuleUnderFile(t *testing.T) {
	a := guardApp(t, `{"paths":["~/file/child"],"prefixes":["~/file/key-"]}`)
	guardRead(t, a, guardWrite(t, a.Home, "file", "ok"), "")
	if err := os.Remove(filepath.Join(a.Home, "file")); err != nil {
		t.Fatal(err)
	}
	guardRead(t, a, guardWrite(t, a.Home, "work/readme", "ok"), "")
}
