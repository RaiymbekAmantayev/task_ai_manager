package actor

import "slices"

// Department roles have the rights of a REPORTER.
const (
	RoleSales      = "SALES"       // ОП
	RoleMentorLead = "MENTOR_LEAD" // руководитель менторов
	RoleAcademic   = "ACADEMIC"    // учебный отдел
	RoleMarketer   = "MARKETER"
)

// AssignableRoles can be given to a person or a project member (everything but OWNER).
var AssignableRoles = []string{RoleAdmin, RoleDeveloper, RoleReporter, RoleViewer, RoleSales, RoleMentorLead, RoleAcademic, RoleMarketer}

// IsReporter reports whether the role only files requests and sees its own.
func IsReporter(role string) bool {
	return slices.Contains([]string{RoleReporter, RoleSales, RoleMentorLead, RoleAcademic, RoleMarketer}, role)
}
