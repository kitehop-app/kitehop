package core

import (
	"errors"
	"testing"
)

func TestRestoreRoutesOnlyTheConfirmedDevice(t *testing.T) {
	for _, tc := range []struct {
		name         string
		nearby, fail bool
	}{
		{"address", false, false}, {"nearby", true, false}, {"storage", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			owner := phone(t, t.TempDir(), &vault{})
			child := phone(t, t.TempDir(), &vault{})
			requests := make(chan [2]string, 2)
			owner.server.Primary().SetRestoreHandler(func(local, peer string) error {
				requests <- [2]string{local, peer}
				if tc.fail {
					return errors.New("storage")
				}
				return nil
			})
			check(t, owner.StartAdd("Host", "new"))
			wait(t, owner, func(v view) bool { return v.Step == "waiting_join" })
			address := owner.n.Addr()
			if tc.nearby {
				check(t, child.SetPeers(address))
				address = ""
			}
			check(t, child.RequestRestore(address, "Phone"))
			code := wait(t, child, func(v view) bool { return v.Step == "code" })
			digits := wait(t, owner, func(v view) bool { return v.Step == "digits" })
			check(t, owner.SubmitDigits(digits.Token, code.Code))
			matched := wait(t, owner, func(v view) bool { return v.Step == "matched" })
			check(t, owner.AcknowledgeMatch(matched.Token))
			confirm := wait(t, child, func(v view) bool { return v.Step == "confirm" })
			if len(requests) != 0 {
				t.Fatal("request before consent")
			}
			check(t, child.Confirm(confirm.Token, true))
			added := wait(t, owner, func(v view) bool { return v.Step == "added" })
			joined := wait(t, child, func(v view) bool { return v.Step == "joined" })
			if !joined.Restore || !added.Restore || added.Replacement != joined.ID || (added.Error == "storage") != tc.fail || len(requests) != 1 {
				t.Fatal("missing confirmation or inaccurate outcome")
			}
			if <-requests != [2]string{added.ID, joined.ID} {
				t.Fatal("wrong identities")
			}
			next := phone(t, t.TempDir(), &vault{})
			addPhone(t, owner, next, "all")
			if len(requests) != 0 || snapshot(t, owner).Restore {
				t.Fatal("choice leaked to normal pairing")
			}
		})
	}
}

func TestRestoreBridgeRequiresTheExactPrimaryRoute(t *testing.T) {
	d := phone(t, t.TempDir(), &vault{})
	primary := "/chats/" + d.server.PrimaryID() + "/restore"
	other := "/chats/00000000000000000000000000000000/restore"
	for _, method := range []string{"GET", "POST"} {
		for _, path := range []string{primary + "?", other, other + "?"} {
			if _, err := d.Request(method, path, ""); err != errInput {
				t.Fatal("unexpected route accepted")
			}
		}
	}
}
