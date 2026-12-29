package backup

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

const (
	PauseFileName      = "restore-paused.json"
	LastBackupFileName = "last-backup.json"
	manifestSnapshot   = "restore-manifest.json"
)

type PauseMarker struct {
	PausedAt     time.Time `json:"pausedAt"`
	SourceSHA256 string    `json:"sourceSha256"`
	Reason       string    `json:"reason"`
}

type LastBackupInfo struct {
	LastBackupAt  time.Time `json:"lastBackupAt"`
	SiteID        string    `json:"siteId"`
	ArchiveSHA256 string    `json:"archiveSha256"`
	Encrypted     bool      `json:"encrypted"`
}

func pausePath(dataDir string) string {
	return filepath.Join(dataDir, PauseFileName)
}

// Paused fails closed whenever the marker path exists (including partial files).
func Paused(dataDir string) bool {
	if dataDir == "" {
		return false
	}
	_, err := os.Lstat(pausePath(dataDir))
	return err == nil
}

func ReadPauseMarker(dataDir string) (PauseMarker, bool) {
	var m PauseMarker
	b, err := readSecretFile(pausePath(dataDir), 16<<10)
	if err != nil || json.Unmarshal(b, &m) != nil {
		return m, false
	}
	return m, true
}

func writePauseMarker(dataDir string, marker PauseMarker) error {
	b, err := json.Marshal(marker)
	if err != nil {
		return err
	}
	return writePrivateAtomic(pausePath(dataDir), b)
}

func writeLastBackup(dataDir string, info LastBackupInfo) error {
	b, err := json.Marshal(info)
	if err != nil {
		return err
	}
	return writePrivateAtomic(filepath.Join(dataDir, LastBackupFileName), b)
}

func ReadLastBackup(dataDir string) (LastBackupInfo, bool) {
	var info LastBackupInfo
	if dataDir == "" {
		return info, false
	}
	b, err := readSecretFile(filepath.Join(dataDir, LastBackupFileName), 16<<10)
	if err != nil || json.Unmarshal(b, &info) != nil || info.LastBackupAt.IsZero() {
		return info, false
	}
	return info, true
}
