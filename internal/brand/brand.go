// Package brand holds the app's name and where it lives, so that a new
// name is set here alone. Messages write {app} for Name and {repo} for
// RepoURL.
package brand

const (
	// Name is the app's name as the user sees it.
	Name = "GameForge"
	// ID is the name in lower case, for files, folders and User-Agents.
	ID = "gameforge"
	// Repo is the GitHub repository, as owner/name.
	Repo = "tschertel/gameforge"
	// RepoURL is the project's page, with the source code and the releases.
	RepoURL = "https://github.com/" + Repo
	// CountURL is the project's server that counts the checks for new
	// versions (see server/README.md).
	CountURL = "https://" + ID + ".tschertel.workers.dev/latest"
)
