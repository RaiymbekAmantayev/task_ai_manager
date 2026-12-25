package specifications

// SectionTemplate describes one mandatory section of a specification (spec §12.2).
type SectionTemplate struct {
	Key   string `json:"key"`
	Title string `json:"title"`
}

// Common sections, in the order mandated by spec §12.2.
var commonSections = []SectionTemplate{
	{"title", "Title"},
	{"goal", "Goal"},
	{"business_problem", "Business Problem"},
	{"current_state", "Current State"},
	{"existing_functionality", "Existing Functionality"},
	{"source_references", "Source References"},
	{"expected_behavior", "Expected Behavior"},
	{"user_stories", "User Stories"},
	{"functional_requirements", "Functional Requirements"},
	{"non_functional_requirements", "Non-functional Requirements"},
	{"business_rules", "Business Rules"},
	{"permissions", "Permissions"},
	{"database_changes", "Database Changes"},
	{"api_changes", "API Changes"},
	{"architecture_changes", "Architecture Changes"},
	{"integrations", "Integrations"},
	{"error_handling", "Error Handling"},
	{"security", "Security"},
	{"edge_cases", "Edge Cases"},
	{"backward_compatibility", "Backward Compatibility"},
	{"tests", "Tests"},
	{"acceptance_criteria", "Acceptance Criteria"},
	{"scope", "Scope"},
	{"out_of_scope", "Out of Scope"},
	{"implementation_plan", "Implementation Plan"},
	{"risks", "Risks"},
	{"rollback_plan", "Rollback Plan"},
	{"open_questions", "Open Questions"},
}

// Additional BUG sections. "Expected Behavior" is shared with the common list.
var bugSections = []SectionTemplate{
	{"reproduction_steps", "Reproduction Steps"},
	{"actual_behavior", "Actual Behavior"},
	{"conditions", "Conditions"},
	{"affected_users", "Affected Users"},
	{"frequency", "Frequency"},
	{"root_cause", "Root Cause (only if confirmed)"},
}

// Template returns the ordered section list for a spec type.
func Template(specType string) []SectionTemplate {
	out := make([]SectionTemplate, 0, len(commonSections)+len(bugSections))
	if specType == "BUG" || specType == "POST_INCIDENT" {
		// bug-specific sections go right after Current State so the document reads naturally
		for _, s := range commonSections {
			out = append(out, s)
			if s.Key == "current_state" {
				out = append(out, bugSections...)
			}
		}
		return out
	}
	return append(out, commonSections...)
}

// RequiredForSubmission lists sections that must be non-empty before a version can go to the customer.
var RequiredForSubmission = []string{"title", "goal", "expected_behavior", "functional_requirements", "acceptance_criteria", "scope"}
