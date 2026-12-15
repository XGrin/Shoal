package protocol

const MethodWorkspaceFolders = "workspace.folders"

type FolderQuery struct {
	Path  string `json:"path"` // Empty starts at the Engine user's home.
	After string `json:"after,omitempty"`
}

type ProjectFolder struct {
	Name       string `json:"name"`
	Path       string `json:"path"`
	Repository bool   `json:"repository,omitempty"`
}

type FolderListing struct {
	Path    string          `json:"path"`
	Parent  string          `json:"parent,omitempty"`
	Folders []ProjectFolder `json:"folders"`
	Next    string          `json:"next,omitempty"`
}
