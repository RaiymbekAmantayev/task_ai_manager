package actor

import (
	"slices"
	"strings"
)

// Department roles have the rights of a REPORTER.
const (
	RoleSales      = "SALES"       // ОП
	RoleMentorLead = "MENTOR_LEAD" // руководитель менторов
	RoleAcademic   = "ACADEMIC"    // учебный отдел
	RoleMarketer   = "MARKETER"
)

// CustomRoleBases are the built-in roles a role added in the dashboard can be based on.
var CustomRoleBases = []string{RoleReporter, RoleViewer, RoleDeveloper}

// CustomRoleCode makes the code of a role added in the dashboard; the base stays readable in it.
func CustomRoleCode(base, suffix string) string { return base + "_" + strings.ToUpper(suffix) }

// IsReporter reports whether the role only files requests and sees its own.
func IsReporter(role string) bool {
	return slices.Contains([]string{RoleReporter, RoleSales, RoleMentorLead, RoleAcademic, RoleMarketer}, role) ||
		strings.HasPrefix(role, RoleReporter+"_")
}
