package protocol

import "strings"

// ReviewURL accepts only public forge names and repository path components.
// Never forward remote credentials, query strings or arbitrary URL schemes.
func ReviewURL(repository string) string {
	parts := strings.Split(repository, "/")
	if len(parts) < 3 {
		return ""
	}
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return ""
		}
		for _, r := range part {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("._-", r)) {
				return ""
			}
		}
	}
	switch parts[0] {
	case "github.com":
		if len(parts) == 3 {
			return "https://" + repository + "/pulls"
		}
	case "gitlab.com":
		return "https://" + repository + "/-/merge_requests"
	case "bitbucket.org":
		if len(parts) == 3 {
			return "https://" + repository + "/pull-requests"
		}
	}
	return ""
}
