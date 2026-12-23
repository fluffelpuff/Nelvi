package ui

import (
	"nelvi.host/internal/hostpath"
	"nelvi.host/internal/install"
	"nelvi.host/internal/instances"
	"nelvi.host/internal/update"
)

// announceUnfinishedReplacement tells on the confirmation page that another,
// unfinished installation under this name is removed. Confirming that page is
// the consent; a resume of the same release keeps everything.
func (m *model) announceUnfinishedReplacement(reg instances.Registry) {
	found, ok := install.FindUnfinishedInstallation(reg, m.installID)
	if !ok {
		return
	}
	release, err := update.ReleaseArtifact(m.installRelease(), m.installBuildMode)
	if err != nil || release == found.Release {
		return
	}
	if newer, err := update.IsNewerRelease(release, found.Release); err != nil || !newer && hostpath.ProductVersion(release) != hostpath.ProductVersion(found.Release) {
		return
	}
	notice := label("Die unvollständige Installation von ", "The unfinished installation of ", m.english) + found.Release +
		label(" wird entfernt und durch dieses Release ersetzt.", " is removed and replaced by this release.", m.english)
	if found.DataPossible {
		m.pending.ReplaceUnfinished = true
		notice = label("WARNUNG: Die unvollständige Installation von ", "WARNING: The unfinished installation of ", m.english) + found.Release +
			label(" wird mit allen bereits gespeicherten Daten gelöscht.", " is deleted including any data it already holds.", m.english)
	}
	m.confirmSummary = notice + "\n" + m.confirmSummary
}
