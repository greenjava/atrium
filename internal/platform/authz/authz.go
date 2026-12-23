// Package authz defines organization roles and their capabilities.
package authz

// Role is an organization-level role assigned to a member.
type Role string

const (
	RoleOwner   Role = "owner"
	RoleTeacher Role = "teacher"
	RoleStudent Role = "student"
)

// Capability is a permission checked by services.
type Capability string

const (
	CapCoursesRead   Capability = "courses.read"
	CapCoursesCreate Capability = "courses.create"
	CapCoursesManage Capability = "courses.manage"
	CapCoursesEnrol  Capability = "courses.enrol"
	CapAuditRead     Capability = "audit.read"
	CapOrgManage     Capability = "org.manage"
)

var roleCapabilities = map[Role]map[Capability]bool{
	RoleOwner: {
		CapCoursesRead:   true,
		CapCoursesCreate: true,
		CapCoursesManage: true,
		CapCoursesEnrol:  true,
		CapAuditRead:     true,
		CapOrgManage:     true,
	},
	RoleTeacher: {
		CapCoursesRead:   true,
		CapCoursesCreate: true,
		CapCoursesManage: true,
		CapCoursesEnrol:  true,
	},
	RoleStudent: {
		CapCoursesRead: true,
	},
}

// Valid reports whether role is a known role.
func Valid(role Role) bool {
	_, ok := roleCapabilities[role]
	return ok
}

// Can reports whether role grants capability.
func Can(role Role, capability Capability) bool {
	caps, ok := roleCapabilities[role]
	if !ok {
		return false
	}
	return caps[capability]
}
