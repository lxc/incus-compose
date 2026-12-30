package watcher

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/moby/patternmatcher"
)

// source is a Watch made ready for matching.
type source struct {
	path    string
	include []matcher
	exclude []matcher
}

// matcher is a Patterns made ready for matching.
type matcher struct {
	root     string
	all      bool
	patterns *patternmatcher.PatternMatcher
}

// match is one path matching one watch, by its index.
type match struct {
	path  string
	watch int
}

func newSource(w Watch) (source, error) {
	path, err := filepath.Abs(w.Path)
	if err != nil {
		return source{}, err
	}

	s := source{path: path}
	if len(w.Include) > 0 {
		m, err := newMatcher(Patterns{Root: path, Patterns: w.Include})
		if err != nil {
			return source{}, err
		}
		s.include = append(s.include, m)
	}
	for _, patterns := range w.Exclude {
		m, err := newMatcher(patterns)
		if err != nil {
			return source{}, err
		}
		s.exclude = append(s.exclude, m)
	}
	return s, nil
}

func newMatcher(p Patterns) (matcher, error) {
	root, err := filepath.Abs(p.Root)
	if err != nil {
		return matcher{}, err
	}

	m := matcher{root: root}
	var relative []string
	for _, pattern := range p.Patterns {
		pattern = strings.TrimSpace(pattern)
		if pattern == "" {
			continue
		}
		pattern, negated := strings.CutPrefix(pattern, "!")
		pattern = filepath.Clean(pattern)
		if filepath.IsAbs(pattern) {
			rel, ok := within(root, pattern)
			if !ok {
				continue
			}
			pattern = rel
		}
		if pattern == "." {
			m.all = !negated
			continue
		}
		if negated {
			pattern = "!" + pattern
		}
		relative = append(relative, pattern)
	}

	m.patterns, err = patternmatcher.New(relative)
	return m, err
}

// matchFiles answers every watch that each of the files belongs to.
func matchFiles(sources []source, files []string) ([]match, error) {
	var found []match
	for _, path := range files {
		for i, s := range sources {
			ok, err := matchSource(s, path)
			if err != nil {
				return found, err
			}
			if ok {
				found = append(found, match{path: path, watch: i})
			}
		}
	}
	return found, nil
}

func matchSource(s source, path string) (bool, error) {
	_, ok := within(s.path, path)
	if !ok {
		return false, nil
	}
	if len(s.include) > 0 {
		included, err := matchAny(s.include, path)
		if err != nil || !included {
			return false, err
		}
	}
	excluded, err := matchAny(s.exclude, path)
	return err == nil && !excluded, err
}

func matchAny(matchers []matcher, path string) (bool, error) {
	for _, m := range matchers {
		rel, ok := within(m.root, path)
		if !ok {
			continue
		}
		if m.all {
			return true, nil
		}
		if rel == "." {
			continue
		}
		ok, err := m.patterns.MatchesOrParentMatches(rel)
		if err != nil || ok {
			return ok, err
		}
	}
	return false, nil
}

// needsDir reports whether any source has something to see in dir.
func needsDir(sources []source, dir string) (bool, error) {
	for _, s := range sources {
		_, ok := within(dir, s.path)
		if ok {
			return true, nil
		}
		_, ok = within(s.path, dir)
		if !ok {
			continue
		}

		// A "!pattern" may bring back something further down.
		final := slices.DeleteFunc(slices.Clone(s.exclude), func(m matcher) bool {
			return m.patterns.Exclusions()
		})
		excluded, err := matchAny(final, dir)
		if err != nil || !excluded {
			return err == nil, err
		}
	}
	return false, nil
}

func isRoot(sources []source, path string) bool {
	return slices.ContainsFunc(sources, func(s source) bool { return s.path == path })
}

// within returns path relative to root, and false when it is outside of it.
func within(root, path string) (string, bool) {
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return rel, true
}
