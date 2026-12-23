package authz

import "testing"

func TestRoleCapabilityMatrix(t *testing.T) {
	caps := []Capability{
		CapCoursesRead,
		CapCoursesCreate,
		CapCoursesManage,
		CapCoursesEnrol,
		CapAuditRead,
		CapOrgManage,
	}
	tests := []struct {
		name string
		role Role
		want map[Capability]bool
	}{
		{
			name: "owner",
			role: RoleOwner,
			want: map[Capability]bool{
				CapCoursesRead: true, CapCoursesCreate: true, CapCoursesManage: true,
				CapCoursesEnrol: true, CapAuditRead: true, CapOrgManage: true,
			},
		},
		{
			name: "teacher",
			role: RoleTeacher,
			want: map[Capability]bool{
				CapCoursesRead: true, CapCoursesCreate: true, CapCoursesManage: true,
				CapCoursesEnrol: true, CapAuditRead: false, CapOrgManage: false,
			},
		},
		{
			name: "student",
			role: RoleStudent,
			want: map[Capability]bool{
				CapCoursesRead: true, CapCoursesCreate: false, CapCoursesManage: false,
				CapCoursesEnrol: false, CapAuditRead: false, CapOrgManage: false,
			},
		},
		{
			name: "unknown",
			role: Role("x"),
			want: map[Capability]bool{
				CapCoursesRead: false, CapCoursesCreate: false, CapCoursesManage: false,
				CapCoursesEnrol: false, CapAuditRead: false, CapOrgManage: false,
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			for _, cap := range caps {
				if got := Can(tc.role, cap); got != tc.want[cap] {
					t.Errorf("Can(%q, %q) = %v, want %v", tc.role, cap, got, tc.want[cap])
				}
			}
		})
	}
}

func TestValidRole(t *testing.T) {
	for _, role := range []Role{RoleOwner, RoleTeacher, RoleStudent} {
		if !Valid(role) {
			t.Errorf("expected %q to be valid", role)
		}
	}
	if Valid(Role("admin")) {
		t.Error("unexpected valid role admin")
	}
}
