package files

import (
	"context"
	"errors"
	"io/fs"
	"unsafe"

	"golang.org/x/sys/windows"
)

func windowsPrincipal(sid *windows.SID) permissionPrincipal {
	if sid == nil {
		return permissionPrincipal{}
	}
	p := permissionPrincipal{ID: sid.String()}
	if account, domain, _, err := sid.LookupAccount(""); err == nil {
		p.Name = account
		if domain != "" {
			p.Name = domain + "\\" + account
		}
	}
	return p
}

func readPermissions(_ context.Context, path string, info fs.FileInfo) (permissions, error) {
	p := permissions{Directory: info.IsDir()}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.GROUP_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return p, err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return p, err
	}
	group, _, err := sd.Group()
	if err != nil {
		return p, err
	}
	p.User, p.Group = windowsPrincipal(owner), windowsPrincipal(group)
	acl, _, err := sd.DACL()
	if err != nil && !errors.Is(err, windows.ERROR_OBJECT_NOT_FOUND) {
		return p, err
	}
	p.Unrestricted = acl == nil
	if acl != nil {
		for i := uint32(0); i < uint32(acl.AceCount); i++ {
			var ace *windows.ACCESS_ALLOWED_ACE
			if err := windows.GetAce(acl, i, &ace); err != nil {
				return p, err
			}
			rule := permissionRule{Type: ace.Header.AceType, Flags: ace.Header.AceFlags, Mask: uint32(ace.Mask)}
			if rule.Type == windows.ACCESS_ALLOWED_ACE_TYPE || rule.Type == windows.ACCESS_DENIED_ACE_TYPE {
				principal := windowsPrincipal((*windows.SID)(unsafe.Pointer(&ace.SidStart)))
				rule.Principal = &principal
			}
			p.Rules = append(p.Rules, rule)
		}
	}
	return p, nil
}

func writePermissions(context.Context, string, PermissionEdit, bool) (bool, error) {
	return false, failure("unsupported", "Windows file permissions are read-only")
}
