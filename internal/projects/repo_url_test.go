package projects

import "testing"

func TestValidateRepoURL(t *testing.T) {
	ok := []string{"https://github.com/user/repo", "https://github.com/user/repo.git", "https://gitlab.example.com/group/sub/repo"}
	bad := []string{
		"github_pat_11ABCDEFG0123456789_abcdefghijklmnopqrstuvwxyzABCDEFGHIJ", // token pasted into the URL field
		"ghp_abcdefghijklmnopqrstuvwxyz0123456789",
		"http://github.com/user/repo",
		"https://github.com",
		"https://user:secret@github.com/user/repo",
		"git@github.com:user/repo.git",
		"",
	}
	for _, u := range ok {
		if err := validateRepoURL(u); err != nil {
			t.Errorf("%q rejected: %v", u, err)
		}
	}
	for _, u := range bad {
		if err := validateRepoURL(u); err == nil {
			t.Errorf("%q accepted", u)
		}
	}
}
