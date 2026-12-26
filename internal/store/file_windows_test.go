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
	token := windows.GetCurrentProcessToken()
	user, err := token.GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	owner, err := tokenOwner(token)
	if err != nil || owner == nil {
		t.Fatalf("default owner: %v", err)
	}
	sid := user.User.Sid.String()
	// Construct foreign owners without requiring permission to take ownership.
	for _, tc := range []struct {
		name, sddl string
		dir, want  bool
	}{
		{"no descriptor", "", true, false},
		{"no owner", "D:P(A;OICI;FA;;;" + sid + ")", true, false},
		{"user", "O:" + sid + "D:P(A;OICI;FA;;;" + sid + ")", true, true},
		{"default owner", "O:" + owner.String() + "D:P(A;OICI;FA;;;" + sid + ")", true, true},
		{"foreign directory owner", "O:WDD:P(A;OICI;FA;;;" + sid + ")", true, false},
		{"foreign file owner", "O:WDD:P(A;;FA;;;" + sid + ")", false, false},
		{"unprotected", "O:" + sid + "D:(A;OICI;FA;;;" + sid + ")", true, false},
		{"inherit only", "O:" + sid + "D:P(A;OICIIO;FA;;;" + sid + ")", true, false},
		{"no propagation", "O:" + sid + "D:P(A;OICINP;FA;;;" + sid + ")", true, false},
		{"files only", "O:" + sid + "D:P(A;OI;FA;;;" + sid + ")", true, false},
		{"other trustee", "O:" + sid + "D:P(A;OICI;FA;;;WD)", true, false},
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
