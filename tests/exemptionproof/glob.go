package main

import (
	"path"
	"strings"
)

// matchGlob reports whether name matches pattern. A "**" segment matches any number of directories, including none;
// every other segment is matched with path.Match.
func matchGlob(pattern, name string) (bool, error) {
	return matchSegments(strings.Split(pattern, "/"), strings.Split(name, "/"))
}

// matchAny reports whether name matches at least one of the patterns.
func matchAny(patterns []string, name string) (bool, error) {
	for _, pattern := range patterns {
		matched, err := matchGlob(pattern, name)
		if err != nil || matched {
			return matched, err
		}
	}
	return false, nil
}

func matchSegments(pattern, name []string) (bool, error) {
	if len(pattern) == 0 {
		return len(name) == 0, nil
	}
	if pattern[0] == "**" {
		for skip := 0; skip <= len(name); skip++ {
			matched, err := matchSegments(pattern[1:], name[skip:])
			if err != nil || matched {
				return matched, err
			}
		}
		return false, nil
	}
	if len(name) == 0 {
		return false, nil
	}
	matched, err := path.Match(pattern[0], name[0])
	if err != nil || !matched {
		return false, err
	}
	return matchSegments(pattern[1:], name[1:])
}
