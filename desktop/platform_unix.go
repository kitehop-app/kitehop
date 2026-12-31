//go:build darwin || linux

package main

import (
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
)

func background(*exec.Cmd) {}

func resizeFrame(uintptr, uint32, uintptr, uintptr) (uintptr, bool) { return 0, false }

func trusted(info os.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && (st.Uid == 0 || st.Uid == uint32(os.Geteuid())) && info.Mode()&0022 == 0
}

func systemChinese() bool {
	if runtime.GOOS == "darwin" {
		prefs, _ := exec.Command("/usr/bin/defaults", "read", "-g", "AppleLanguages").Output()
		languages := strings.FieldsFunc(string(prefs), func(r rune) bool { return strings.ContainsRune("()\", \n\r\t", r) })
		if len(languages) != 0 {
			return chinese(languages[0])
		}
		b, _ := exec.Command("/usr/bin/defaults", "read", "-g", "AppleLocale").Output()
		return chinese(string(b))
	}
	return false
}
