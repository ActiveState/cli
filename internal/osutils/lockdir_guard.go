package osutils

import (
	"path/filepath"
	"strings"

	"github.com/ActiveState/cli/internal/errs"
)

// CheckLockTarget refuses a directory that LockDirToAdmins must never take over: a filesystem root, the home
// directory or any directory that contains it, the directory that holds the profiles and anything in another user's
// profile, and each of the protected directories given (the caller names the system folders, such as Program Files).
// Locking re-owns and resets the ACL of everything beneath the directory, so on one of those it would rewrite ownership
// on files that are not part of the install.
//
// A path is made absolute, then judged both as spelled and with the links in it resolved (junctions included on
// Windows, see resolveLinks), so a junction to the profiles directory is refused like the directory itself.
func CheckLockTarget(dir, home string, protected ...string) error {
	// Resolve a relative dir first: ".." or "." says nothing about what it points at until it is absolute
	abs, err := filepath.Abs(dir)
	if err != nil {
		return errs.Wrap(err, "Could not resolve %s", dir)
	}
	homes := spellings(home)
	var protectedDirs []string
	for _, p := range protected {
		protectedDirs = append(protectedDirs, spellings(p)...)
	}
	var profilesRoots []string
	for _, h := range homes {
		// Profiles live side by side under one directory. When home sits directly under a root there is no such
		// directory worth guarding, and refusing every child of a root would refuse any install under it.
		if parent := filepath.Dir(h); filepath.Dir(parent) != parent {
			profilesRoots = append(profilesRoots, parent)
		}
	}

	candidates := spellings(abs)
	// The last spelling is the resolved one: links followed and, on Windows, 8.3 short names expanded
	canonical := candidates[len(candidates)-1]
	for _, candidate := range candidates {
		if filepath.Dir(candidate) == candidate {
			return errs.New("refusing to restrict %s: it is a filesystem root", dir)
		}
		for _, h := range homes {
			if sameDir(candidate, h) || containsDir(candidate, h) {
				return errs.New("refusing to restrict %s: it is, or contains, your home directory %s", dir, home)
			}
		}
		for _, p := range protectedDirs {
			if sameDir(candidate, p) {
				return errs.New("refusing to restrict %s: it is a system folder", dir)
			}
		}
		for _, root := range profilesRoots {
			// Whether it is your own profile or someone else's is decided on the resolved path: a short name such as
			// C:\Users\RUNNER~1 spells your home differently, and a link in your home can lead into another profile.
			if sameDir(candidate, root) || (containsDir(root, candidate) && !underAny(canonical, homes)) {
				// Another user's profile, or anything in it: that user controls the parents and could swap the
				// locked folder out for their own
				return errs.New("refusing to restrict %s: it holds, or is in, another user's profile", dir)
			}
		}
	}
	return nil
}

// spellings returns a path as given and with its links resolved, cleaned and without duplicates. An empty path has none.
func spellings(path string) []string {
	if path == "" {
		return nil
	}
	clean := filepath.Clean(path)
	if resolved := resolveExisting(clean); resolved != clean {
		return []string{clean, resolved}
	}
	return []string{clean}
}

// CanonicalPath returns path made absolute, with the links in the part of it that exists resolved.
func CanonicalPath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", errs.Wrap(err, "Could not resolve %s", path)
	}
	return resolveExisting(abs), nil
}

// resolveExisting resolves the links in the longest existing prefix of path, so a directory that does not exist yet
// below a junction is still judged by where the junction leads.
func resolveExisting(path string) string {
	rest := ""
	for p := path; ; {
		if resolved, err := resolveLinks(p); err == nil {
			return filepath.Join(resolved, rest)
		}
		parent := filepath.Dir(p)
		if parent == p {
			return path
		}
		rest = filepath.Join(filepath.Base(p), rest)
		p = parent
	}
}

// sameDir and containsDir decide what to refuse. They ignore case the way Unicode does, which equates a few names the
// file system keeps apart, such as K and the Kelvin sign; here that only refuses more. What is accepted because of where
// it lies must use samePath and isInside, or an exact comparison, instead.
func sameDir(a, b string) bool {
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}

// underAny reports whether path is one of dirs or lies below one of them. It exempts paths, so it is strict about case.
func underAny(path string, dirs []string) bool {
	for _, d := range dirs {
		if samePath(path, d) || isInside(d, path) {
			return true
		}
	}
	return false
}

// containsDir reports whether child lies below parent.
func containsDir(parent, child string) bool {
	parent = strings.TrimSuffix(strings.ToLower(filepath.Clean(parent)), string(filepath.Separator))
	return strings.HasPrefix(strings.ToLower(filepath.Clean(child)), parent+string(filepath.Separator))
}

// samePath reports whether a and b are the same path, ignoring the case of ASCII letters only. Windows ignores that too,
// except below a folder that was set to be case-sensitive.
func samePath(a, b string) bool {
	return foldASCII(filepath.Clean(a)) == foldASCII(filepath.Clean(b))
}

// isInside reports whether child lies below parent, comparing like samePath.
func isInside(parent, child string) bool {
	parent = strings.TrimSuffix(foldASCII(filepath.Clean(parent)), string(filepath.Separator))
	return strings.HasPrefix(foldASCII(filepath.Clean(child)), parent+string(filepath.Separator))
}

// foldASCII lowercases ASCII letters. It works on bytes because Windows names need not be valid Unicode, and mapping
// runes would turn different invalid ones into the same replacement character.
func foldASCII(s string) string {
	b := []byte(s)
	for i, c := range b {
		if 'A' <= c && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}
