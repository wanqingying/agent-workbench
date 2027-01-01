package privatefile

import (
	"golang.org/x/sys/windows"
	"os"
	"path/filepath"
	"testing"
)

func TestPrivateACL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private")
	if err := os.WriteFile(path, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	if IsPrivate(path) {
		t.Fatal("accepted inherited ACL")
	}
	if err := Write(path, []byte("test")); err != nil {
		t.Fatal(err)
	}
	got, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	acl, _, err := got.DACL()
	if err != nil || acl == nil || acl.AceCount != 1 || !IsPrivate(path) {
		t.Fatal("expected a protected ACL with just the current user")
	}
}
