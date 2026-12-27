package source

import (
	"strings"

	"octobucket/backend/internal/rpc"
)

// ProblemRootParent is a root folder with a ".." element (a field error of
// the settings, and the detail of a refused connection saved with one).
const ProblemRootParent = "rootParentFolder"

// CleanRoot is the folder on a server a connection starts in, as typed, in
// the one form a kind keeps in its settings and its StorageRoot, Files and
// Remote start from: absolute and clean ("/a/b", "/" for the top), "" for
// none (the folder the server logs the user into). A ".." is a problem of
// field: a server resolves it through links, the paths made of the root go
// by names, and jobs compare folders by StorageRoot, so the two would be
// told apart where they are one folder.
func CleanRoot(field, root string) (string, error) {
	root = strings.TrimSpace(root)
	if root == "" {
		return "", nil
	}
	clean, err := CleanTypedPath(root)
	if err != nil {
		return root, rpc.Problemf(field, ProblemRootParent, `the folder must not contain ".."`)
	}
	return "/" + clean, nil
}
