package files

import (
	"context"
	"os"
)

type PermissionEdit struct {
	User  string  `json:"user,omitempty"`
	Group string  `json:"group,omitempty"`
	Mode  *uint16 `json:"mode,omitempty"`
}

type permissionPrincipal struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

type permissionRule struct {
	Principal *permissionPrincipal `json:"principal,omitempty"`
	Type      uint8                `json:"type"`
	Mask      uint32               `json:"mask"`
	Flags     uint8                `json:"flags"`
}

type permissions struct {
	User         permissionPrincipal   `json:"user"`
	Group        permissionPrincipal   `json:"group"`
	Users        []permissionPrincipal `json:"users,omitempty"`
	Groups       []permissionPrincipal `json:"groups,omitempty"`
	Mode         *uint16               `json:"mode,omitempty"`
	Directory    bool                  `json:"directory"`
	Editable     bool                  `json:"editable"`
	Rules        []permissionRule      `json:"rules,omitempty"`
	Unrestricted bool                  `json:"unrestricted,omitempty"`
}

func (s *Service) permissionOperation(ctx context.Context, req Request) (result, error) {
	var out result
	path, err := absolute(req.Path)
	if err != nil {
		return out, err
	}
	if req.Op == "permissions.get" {
		info, err := os.Lstat(path)
		if err == nil {
			out.data, err = readPermissions(ctx, path, info)
		}
		return out, err
	}
	if req.Permissions == nil {
		return out, failure("invalid_request", "permission changes required")
	}
	s.mutations.Lock()
	defer s.mutations.Unlock()
	if err := ctx.Err(); err != nil {
		return out, err
	}
	changed, err := writePermissions(ctx, path, *req.Permissions, req.Recursive)
	if changed {
		out.Path = path
	}
	return out, err
}
