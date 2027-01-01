package privatefile

import (
	"os"
	"strings"

	"golang.org/x/sys/windows"
)

func descriptor() (*windows.SECURITY_DESCRIPTOR, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	return windows.SecurityDescriptorFromString("D:P(A;;FA;;;" + user.User.Sid.String() + ")")
}

func protect(path string) error {
	sd, err := descriptor()
	if err != nil {
		return err
	}
	acl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil)
}

func restricted(path string, _ os.FileInfo) bool {
	want, err := descriptor()
	if err != nil {
		return false
	}
	got, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return false
	}
	// NTFS can retain the auto-inherited control flag even on a protected
	// DACL. Require protection and the exact single user ACE in both cases.
	actual := strings.Replace(got.String(), "D:PAI(", "D:P(", 1)
	return actual != "" && actual == want.String()
}
