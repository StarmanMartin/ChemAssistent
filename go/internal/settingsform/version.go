package settingsform

import (
	"fmt"
	"strings"

	"github.com/StarmanMartin/ChemAssistent/go/internal/apiversions"
)

// VersionItem is a row of the version combo.
type VersionItem struct{ ID, Label string }

// VersionState is everything the Chemotion tab's version row and its note are made of (the port of
// settings.py's _fill_api_versions / _update_api_button / _update_api_note). Branches are not offered:
// the Go app installs release tags on the Jupyter server, it has no git.
type VersionState struct {
	// Tags are the released versions, newest first (nil until listed).
	Tags []string
	// Developer: the row lists every release instead of the ELN versions.
	Developer bool
	// Choice is the combo id the user picked ("" = the detected / installed one).
	Choice string
	// Detected is the server's ELN version, ELNURL the URL it came from, ELNError why it is unknown.
	Detected, ELNURL, ELNError string
	// Busy: the releases are loading, or an install runs.
	Busy bool
	// ListError is why the releases could not be listed.
	ListError string
	// InstallText is the last install's message ("" until one ran).
	InstallText string
	// Installed is the workspace's release (tag, branch): apiversions.InstalledTag/InstalledBranch.
	InstalledTag, InstalledBranch string
}

// InstalledLabel is "v312.0.1", "branch x" or "" (apiversions.InstalledLabel).
func (s *VersionState) InstalledLabel() string {
	switch {
	case s.InstalledBranch != "":
		return "branch " + s.InstalledBranch
	default:
		return s.InstalledTag
	}
}

// Release is the release for ELN version eln, false without tags or a line.
func (s *VersionState) Release(eln string) (apiversions.Release, bool) {
	if len(s.Tags) == 0 || eln == "" {
		return apiversions.Release{}, false
	}
	r, err := apiversions.ReleaseFor(eln, s.Tags)
	return r, err == nil
}

// RowLabel is the label of the row.
func (s *VersionState) RowLabel() string {
	if s.Developer {
		return "chemotion_api version"
	}
	return "Chemotion version"
}

// Items are the combo's rows and the id to select: in developer mode every release, else the ELN
// versions that have one, preselecting the choice, the server's version, the installed one, the newest.
func (s *VersionState) Items() (items []VersionItem, active string) {
	if s.Developer {
		for _, name := range s.Tags {
			label := name
			if name == s.InstalledTag && s.InstalledBranch == "" {
				label += " (installed)"
			}
			items = append(items, VersionItem{name, label})
		}
		switch {
		case has(s.Tags, s.Choice):
			active = s.Choice
		case has(s.Tags, s.InstalledTag) && s.InstalledBranch == "":
			active = s.InstalledTag
		case len(s.Tags) > 0:
			active = s.Tags[0]
		}
		return
	}
	var ids []string
	for _, eln := range apiversions.ELNVersions(s.Tags) {
		release, ok := s.Release(eln)
		if !ok {
			continue
		}
		ids = append(ids, eln)
		mark := ""
		if release.Tag == s.InstalledTag && s.InstalledBranch == "" {
			mark = " (installed)"
		}
		items = append(items, VersionItem{eln, fmt.Sprintf("%s → chemotionapi %s%s", eln, release.Tag, mark)})
	}
	candidates := []string{s.Choice}
	if detected, ok := s.Release(s.Detected); ok {
		candidates = append(candidates, detected.ELN)
	}
	if s.InstalledTag != "" && s.InstalledBranch == "" {
		candidates = append(candidates, apiversions.ELNOf(s.InstalledTag))
	}
	if len(ids) > 0 {
		candidates = append(candidates, ids[0])
	}
	for _, c := range candidates {
		if c != "" && has(ids, c) {
			return items, c
		}
	}
	return items, ""
}

func has(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// SelectedRef is what Install installs for the combo id chosen: a tag, or "" (nothing chosen).
func (s *VersionState) SelectedRef(chosen string) string {
	if chosen == "" {
		return ""
	}
	if s.Developer {
		return chosen
	}
	if r, ok := s.Release(chosen); ok {
		return r.Tag
	}
	return ""
}

// Button is the install button for the chosen id: its label and whether it can be clicked.
func (s *VersionState) Button(chosen string) (label string, sensitive bool) {
	ref := s.SelectedRef(chosen)
	current := ref != "" && ref == s.InstalledTag && s.InstalledBranch == ""
	label = "Install"
	if current {
		label = "Installed"
	}
	return label, !s.Busy && ref != "" && !current
}

// Note is the text under the row.
func (s *VersionState) Note() string {
	var lines []string
	eln := ""
	if s.InstalledTag != "" {
		eln = apiversions.ELNOf(s.InstalledTag)
	}
	switch {
	case s.InstallText != "":
		lines = append(lines, s.InstallText)
	case s.InstalledTag != "" && s.InstalledBranch == "" && eln != "":
		lines = append(lines, fmt.Sprintf("Installed: chemotionapi %s (for ELN %s).", s.InstalledTag, eln))
	default:
		label := s.InstalledLabel()
		if label == "" {
			label = "unknown"
		}
		lines = append(lines, fmt.Sprintf("Installed: %s.", label))
	}
	if s.Detected != "" {
		line := fmt.Sprintf("Your Chemotion (%s) runs ELN %s.", s.ELNURL, s.Detected)
		if r, ok := s.Release(s.Detected); ok && !r.Exact {
			line += fmt.Sprintf(" There is no release for it yet, the nearest lower one is for ELN %s.", r.ELN)
		}
		lines = append(lines, line)
		if s.InstalledBranch == "" {
			var tags []string
			if len(s.Tags) > 0 {
				tags = s.Tags
			}
			if warning := apiversions.CheckInstalled(s.Detected, tags, s.InstalledTag, apiversions.SettingsAdvice); warning != "" {
				lines = append(lines, strings.Replace(warning, apiversions.SettingsAdvice, "", 1)) // we are there
			}
		}
	} else if s.ELNError != "" {
		lines = append(lines, "Could not read the Chemotion version: "+s.ELNError)
	}
	switch {
	case s.Busy && len(s.Tags) == 0 && s.ListError == "":
		lines = append(lines, "Loading the released versions...")
	case s.ListError != "":
		lines = append(lines, "Cannot list the released versions: "+s.ListError)
	case len(s.Tags) == 0:
		lines = append(lines, "No released version found.")
	case s.Developer:
		n := len(s.Tags)
		plural := "s"
		if n == 1 {
			plural = ""
		}
		lines = append(lines, fmt.Sprintf("%d released version%s.", n, plural))
	}
	return strings.Join(lines, "\n")
}
