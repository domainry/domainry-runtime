package privatefile

import (
	"testing"

	"golang.org/x/sys/windows"
)

func TestPrivateRejectsOtherReadersAndUnrestrictedAccess(t *testing.T) {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sid := u.User.Sid.String()
	for _, acl := range []string{"D:P(A;;FA;;;WD)", "D:P(A;;FA;;;" + sid + ")(A;;FR;;;WD)", "D:P"} {
		sd, err := windows.SecurityDescriptorFromString("O:" + sid + acl)
		if err != nil {
			t.Fatal(err)
		}
		if private(sd) {
			t.Fatalf("accepted invalid ACL %s", acl)
		}
	}
}
