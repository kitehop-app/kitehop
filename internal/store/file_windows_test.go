package store

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestRejectInsecurePaths(t *testing.T) {
	parent := filepath.Join(t.TempDir(), "private")
	if err := makePrivateDir(parent); err != nil {
		t.Fatal(err)
	}
	if err := checkPath(parent, os.ModeDir|0o700); err != nil {
		t.Fatal(err)
	}
	// Files may inherit a user-only ACL. The database directory itself must
	// be protected against future changes to its parent's permissions.
	file := filepath.Join(parent, "inherited.db")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkPath(file, 0o600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(parent, "inherited")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	keys := &testKeys{dir: t.TempDir()}
	if s, err := Open(t.Context(), dir, keys); err == nil || keys.sets != 0 {
		if s != nil {
			s.Close()
		}
		t.Fatalf("opened an unprotected directory or saved a key: %v", err)
	}
}

func TestWindowsPrivateDescriptor(t *testing.T) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sid := user.User.Sid.String()
	owner := "O:" + sid
	full := "(A;OICI;FA;;;" + sid + ")"
	// BA = BUILTIN\Administrators, SY = SYSTEM, WD = Everyone.
	// Construct descriptors without requiring permission to take ownership.
	for _, tc := range []struct {
		name, sddl string
		dir, want  bool
	}{
		{"no descriptor", "", true, false},
		{"no owner", "D:P" + full, true, false},
		{"user", owner + "D:P" + full, true, true},
		{"generic all", owner + "D:P(A;OICI;GA;;;" + sid + ")", true, true},
		{"generic read", owner + "D:P(A;OICI;GR;;;" + sid + ")", true, false},
		{"administrators owner", "O:BAD:P" + full, true, true},
		{"system owner", "O:SYD:P" + full, true, true},
		{"trusted trustees", owner + "D:P(A;;FA;;;SY)" + full + "(A;OICI;FR;;;BA)", true, true},
		{"additional user entry", owner + "D:P(A;;FR;;;" + sid + ")" + full, true, true},
		{"inherited file", "O:BAD:(A;ID;FA;;;SY)(A;ID;FA;;;" + sid + ")", false, true},
		{"foreign directory owner", "O:WDD:P" + full, true, false},
		{"foreign file owner", "O:WDD:P(A;;FA;;;" + sid + ")", false, false},
		{"unprotected", owner + "D:" + full, true, false},
		{"missing user", owner + "D:P(A;OICI;FA;;;BA)", true, false},
		{"read only", owner + "D:P(A;OICI;FR;;;" + sid + ")", true, false},
		{"inherit only", owner + "D:P(A;OICIIO;FA;;;" + sid + ")", true, false},
		{"no propagation", owner + "D:P(A;OICINP;FA;;;" + sid + ")", true, false},
		{"split inheritance", owner + "D:P(A;OI;FA;;;" + sid + ")(A;CI;FA;;;" + sid + ")", true, false},
		{"other trustee", owner + "D:P" + full + "(A;;FR;;;WD)", true, false},
		{"denied access", owner + "D:P(D;;FR;;;BA)" + full, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var sd *windows.SECURITY_DESCRIPTOR
			if tc.sddl != "" {
				var err error
				sd, err = windows.SecurityDescriptorFromString(tc.sddl)
				if err != nil {
					t.Fatal(err)
				}
			}
			if got, err := privateDescriptor(sd, tc.dir); err != nil || got != tc.want {
				t.Fatalf("private = %t, %v; want %t", got, err, tc.want)
			}
		})
	}
}
