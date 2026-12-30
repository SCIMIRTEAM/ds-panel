package upgrade

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

const (
	DefaultSourceURL        = "https://api.github.com/repos/SCIMIRTEAM/ds-panel/releases"
	ChannelStable           = "stable"
	ChannelPrerelease       = "prerelease"
	DeployModeDocker        = "docker"
	DeployModeSystemd       = "systemd"
	DeployModeStandalone    = "standalone"
	DefaultCacheTTL         = 10 * time.Minute
	DefaultMinCheckInterval = 30 * time.Second
	maxHistoryEntries       = 50
	maxLogEntries           = 300
)

var (
	ErrUpgradeInProgress = errors.New("upgrade_in_progress")
	ErrCheckDisabled     = errors.New("upgrade_check_disabled")
	ErrRateLimited       = errors.New("upgrade_rate_limited")
	ErrSourceUnavailable = errors.New("upgrade_source_unavailable")
	ErrReleaseNotFound   = errors.New("release_not_found")
	ErrAssetNotFound     = errors.New("asset_not_found")
	ErrBackupKeyRequired = errors.New("backup_key_required")
	ErrDockerDeployment  = errors.New("docker_deployment")
	ErrBinaryDirReadOnly = errors.New("binary_dir_readonly")
	ErrRestorePaused     = errors.New("restore_paused")
	ErrNoRollbackTarget  = errors.New("no_rollback_target")
	ErrSchemaRollback    = errors.New("schema_incompatible_rollback")
	ErrInvalidSettings   = errors.New("invalid_upgrade_settings")
)

type Settings struct {
	Enabled         bool     `json:"enabled"`
	SourceURL       string   `json:"sourceUrl"`
	Channel         string   `json:"channel"`
	ExtraPublicKeys []string `json:"extraPublicKeys"`
}

type ReleaseAsset struct {
	Name        string `json:"name"`
	Size        int64  `json:"size"`
	DownloadURL string `json:"downloadUrl"`
}

type CachedRelease struct {
	Tag         string         `json:"tag"`
	Name        string         `json:"name"`
	Body        string         `json:"body"`
	Prerelease  bool           `json:"prerelease"`
	PublishedAt time.Time      `json:"publishedAt"`
	HTMLURL     string         `json:"htmlUrl"`
	Assets      []ReleaseAsset `json:"assets"`
}

type ReleaseInfo struct {
	Tag          string      `json:"tag"`
	Version      string      `json:"version"`
	Name         string      `json:"name"`
	Body         string      `json:"body"`
	Blocks       []NoteBlock `json:"blocks,omitempty"`
	Prerelease   bool        `json:"prerelease"`
	PublishedAt  time.Time   `json:"publishedAt"`
	HTMLURL      string      `json:"htmlUrl,omitempty"`
	HasAsset     bool        `json:"hasAsset"`
	AssetName    string      `json:"assetName,omitempty"`
	AssetSize    int64       `json:"assetSize,omitempty"`
	HasChecksums bool        `json:"hasChecksums"`
	HasSignature bool        `json:"hasSignature"`
	IsCurrent    bool        `json:"isCurrent"`
	IsDowngrade  bool        `json:"isDowngrade"`
}

type Cache struct {
	SourceURL          string          `json:"sourceUrl"`
	FetchedAt          time.Time       `json:"fetchedAt"`
	ETag               string          `json:"etag,omitempty"`
	RateLimitRemaining int             `json:"rateLimitRemaining"`
	RateLimitUntil     time.Time       `json:"rateLimitUntil,omitempty"`
	Releases           []CachedRelease `json:"releases"`
}

type CheckResult struct {
	CheckedAt *time.Time    `json:"checkedAt,omitempty"`
	Cached    bool          `json:"cached"`
	Disabled  bool          `json:"disabled"`
	Latest    *ReleaseInfo  `json:"latest,omitempty"`
	HasUpdate bool          `json:"hasUpdate"`
	Releases  []ReleaseInfo `json:"releases"`
	Error     string        `json:"error,omitempty"`
}

type StepStatus struct {
	Key        string     `json:"key"`
	Label      string     `json:"label"`
	State      string     `json:"state"` // pending | running | done | skipped | failed | rolled_back
	Message    string     `json:"message,omitempty"`
	StartedAt  *time.Time `json:"startedAt,omitempty"`
	FinishedAt *time.Time `json:"finishedAt,omitempty"`
}

type LogEntry struct {
	At      time.Time `json:"at"`
	Level   string    `json:"level"` // info | warn | error
	Step    string    `json:"step,omitempty"`
	Message string    `json:"message"`
}

type JobStatus struct {
	ID             string       `json:"id"`
	Action         string       `json:"action"` // upgrade | rollback
	State          string       `json:"state"`  // idle | running | succeeded | rolled_back | migration_required | failed
	FromVersion    string       `json:"fromVersion"`
	ToVersion      string       `json:"toVersion"`
	AllowDowngrade bool         `json:"allowDowngrade,omitempty"`
	CurrentStep    string       `json:"currentStep,omitempty"`
	Steps          []StepStatus `json:"steps"`
	Logs           []LogEntry   `json:"logs"`
	BackupArchive  string       `json:"backupArchive,omitempty"`
	Error          string       `json:"error,omitempty"`
	Guidance       string       `json:"guidance,omitempty"`
	HelperPID      int          `json:"helperPid,omitempty"`
	StartedAt      time.Time    `json:"startedAt"`
	UpdatedAt      time.Time    `json:"updatedAt"`
	FinishedAt     *time.Time   `json:"finishedAt,omitempty"`
}

type HistoryEntry struct {
	ID            string    `json:"id"`
	Action        string    `json:"action"`
	FromVersion   string    `json:"fromVersion"`
	ToVersion     string    `json:"toVersion"`
	State         string    `json:"state"`
	BackupArchive string    `json:"backupArchive,omitempty"`
	Error         string    `json:"error,omitempty"`
	Guidance      string    `json:"guidance,omitempty"`
	Actor         string    `json:"actor,omitempty"`
	StartedAt     time.Time `json:"startedAt"`
	FinishedAt    time.Time `json:"finishedAt"`
	DurationMs    int64     `json:"durationMs"`
}

type RollbackInfo struct {
	PreviousVersion       string    `json:"previousVersion"`
	TargetVersion         string    `json:"targetVersion"`
	BinaryPath            string    `json:"binaryPath"`
	BackupBinaryPath      string    `json:"backupBinaryPath"`
	PreviousBinarySHA256  string    `json:"previousBinarySha256"`
	BackupArchivePath     string    `json:"backupArchivePath,omitempty"`
	BackupArchiveSHA256   string    `json:"backupArchiveSha256,omitempty"`
	PreviousSchemaVersion int       `json:"previousSchemaVersion"`
	CreatedAt             time.Time `json:"createdAt"`
}

type ServerMeta struct {
	PID        int      `json:"pid"`
	BootID     string   `json:"bootId"`
	BinaryPath string   `json:"binaryPath"`
	Args       []string `json:"args"`
	// LaunchArgs holds non-sensitive explicit CLI arguments (serve --data ... --listen ...)
	// used to relaunch the service when env-only configuration is unavailable to the helper.
	LaunchArgs []string  `json:"launchArgs,omitempty"`
	WorkDir    string    `json:"workDir,omitempty"`
	ReadyzURL  string    `json:"readyzUrl"`
	DeployMode string    `json:"deployMode"`
	StartedAt  time.Time `json:"startedAt"`
}

// JobSpec is passed to the detached helper process via a private 0600 file.
// It never stores secrets or database passwords.
type JobSpec struct {
	JobID                string   `json:"jobId"`
	Action               string   `json:"action"` // upgrade | rollback
	TargetVersion        string   `json:"targetVersion,omitempty"`
	CurrentVersion       string   `json:"currentVersion"`
	AllowDowngrade       bool     `json:"allowDowngrade,omitempty"`
	Force                bool     `json:"force,omitempty"`
	DataDir              string   `json:"dataDir"`
	KeyFile              string   `json:"keyFile"`
	BackupDir            string   `json:"backupDir,omitempty"`
	BinaryPath           string   `json:"binaryPath"`
	HelperBinaryPath     string   `json:"helperBinaryPath,omitempty"`
	DeployMode           string   `json:"deployMode"`
	SystemdService       string   `json:"systemdService,omitempty"`
	ServerPID            int      `json:"serverPid,omitempty"`
	ServerBootID         string   `json:"serverBootId,omitempty"`
	ServerArgs           []string `json:"serverArgs,omitempty"`
	ServerLaunchArgs     []string `json:"serverLaunchArgs,omitempty"`
	ServerWorkDir        string   `json:"serverWorkDir,omitempty"`
	ReadyzURL            string   `json:"readyzUrl,omitempty"`
	ActorID              string   `json:"actorId,omitempty"`
	ActorEmail           string   `json:"actorEmail,omitempty"`
	AllowLocalTest       bool     `json:"allowLocalTest,omitempty"`
	SourceURL            string   `json:"sourceUrl,omitempty"`
	Channel              string   `json:"channel,omitempty"`
	CheckEnabled         bool     `json:"checkEnabled"`
	BuiltinPublicKey     string   `json:"builtinPublicKey,omitempty"`
	EnvPublicKeys        []string `json:"envPublicKeys,omitempty"`
	BackupKeyFile        string   `json:"backupKeyFile,omitempty"`
	BackupPassphraseFile string   `json:"backupPassphraseFile,omitempty"`
	DBMigrationUser      string   `json:"dbMigrationUser,omitempty"`
	DBMigrationPassFile  string   `json:"dbMigrationPassFile,omitempty"`
}

type RuntimeInfo struct {
	DeployMode        string `json:"deployMode"`
	CanSelfUpgrade    bool   `json:"canSelfUpgrade"`
	BlockReason       string `json:"blockReason,omitempty"`
	ManualGuidance    string `json:"manualGuidance,omitempty"`
	HasPublicKey      bool   `json:"hasPublicKey"`
	HasBackupKey      bool   `json:"hasBackupKey"`
	HasMigrationCreds bool   `json:"hasMigrationCreds"`
	BinaryDirWritable bool   `json:"binaryDirWritable"`
	CanRollback       bool   `json:"canRollback"`
	RollbackVersion   string `json:"rollbackVersion,omitempty"`
}

type PauseMarker struct {
	PausedAt time.Time `json:"pausedAt"`
	Reason   string    `json:"reason"`
}

func upgradeDir(dataDir string) string {
	return filepath.Join(dataDir, "upgrade")
}

func pauseMarkerPath(dataDir string) string {
	return filepath.Join(upgradeDir(dataDir), "paused.json")
}

// Paused reports whether background workers and callbacks should pause for an
// active upgrade. Fails closed if the marker path exists.
func Paused(dataDir string) bool {
	if dataDir == "" {
		return false
	}
	_, err := os.Lstat(pauseMarkerPath(dataDir))
	return err == nil
}

func SetPaused(dataDir, reason string) error {
	b, err := json.Marshal(PauseMarker{PausedAt: time.Now().UTC(), Reason: reason})
	if err != nil {
		return err
	}
	return writePrivateAtomic(pauseMarkerPath(dataDir), b)
}

func ClearPaused(dataDir string) error {
	if dataDir == "" {
		return nil
	}
	err := os.Remove(pauseMarkerPath(dataDir))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func WriteServerMeta(dataDir string, meta ServerMeta) error {
	if dataDir == "" {
		return nil
	}
	if meta.BootID == "" {
		meta.BootID = randomID()
	}
	if meta.StartedAt.IsZero() {
		meta.StartedAt = time.Now().UTC()
	}
	b, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	return writePrivateAtomic(filepath.Join(upgradeDir(dataDir), "server.json"), b)
}

func ReadServerMeta(dataDir string) (ServerMeta, bool) {
	var meta ServerMeta
	if dataDir == "" {
		return meta, false
	}
	b, err := readPrivateFile(filepath.Join(upgradeDir(dataDir), "server.json"), 32<<10)
	if err != nil || json.Unmarshal(b, &meta) != nil || meta.PID <= 0 {
		return meta, false
	}
	return meta, true
}

func RemoveServerMeta(dataDir string, pid int) {
	if dataDir == "" {
		return
	}
	meta, ok := ReadServerMeta(dataDir)
	if ok && meta.PID == pid {
		_ = os.Remove(filepath.Join(upgradeDir(dataDir), "server.json"))
	}
}

func NewUpgradeSteps() []StepStatus {
	return []StepStatus{
		{Key: "download", Label: "下载", State: "pending"},
		{Key: "verify", Label: "校验", State: "pending"},
		{Key: "backup", Label: "备份", State: "pending"},
		{Key: "pause", Label: "停止任务", State: "pending"},
		{Key: "replace", Label: "替换", State: "pending"},
		{Key: "migrate", Label: "迁移", State: "pending"},
		{Key: "restart", Label: "重启", State: "pending"},
		{Key: "healthcheck", Label: "健康检查", State: "pending"},
	}
}

func NewRollbackSteps() []StepStatus {
	return []StepStatus{
		{Key: "verify", Label: "校验备份", State: "pending"},
		{Key: "pause", Label: "停止任务", State: "pending"},
		{Key: "replace", Label: "恢复程序", State: "pending"},
		{Key: "restart", Label: "重启", State: "pending"},
		{Key: "healthcheck", Label: "健康检查", State: "pending"},
	}
}

func randomID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func readPrivateFile(path string, limit int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return nil, os.ErrNotExist
	}
	return os.ReadFile(path)
}

func writePrivateAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".tmp-upgrade-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err := f.Chmod(0600); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	_ = syncDir(dir)
	return nil
}

func (m *Manager) settingsPath() string {
	return filepath.Join(upgradeDir(m.cfg.DataDir), "settings.json")
}
func (m *Manager) cachePath() string  { return filepath.Join(upgradeDir(m.cfg.DataDir), "cache.json") }
func (m *Manager) statusPath() string { return filepath.Join(upgradeDir(m.cfg.DataDir), "status.json") }
func (m *Manager) historyPath() string {
	return filepath.Join(upgradeDir(m.cfg.DataDir), "history.json")
}
func (m *Manager) rollbackPath() string {
	return filepath.Join(upgradeDir(m.cfg.DataDir), "rollback.json")
}
func (m *Manager) lockPath() string { return filepath.Join(upgradeDir(m.cfg.DataDir), "upgrade.lock") }
func (m *Manager) startLockPath() string {
	return filepath.Join(upgradeDir(m.cfg.DataDir), "start.lock")
}

func (m *Manager) LoadSettings() Settings {
	def := Settings{
		Enabled:   m.cfg.DefaultEnabled,
		SourceURL: m.cfg.DefaultSourceURL,
		Channel:   m.cfg.DefaultChannel,
	}
	if def.SourceURL == "" {
		def.SourceURL = DefaultSourceURL
	}
	if def.Channel != ChannelPrerelease {
		def.Channel = ChannelStable
	}
	if m.cfg.DataDir == "" {
		def.ExtraPublicKeys = []string{}
		return def
	}
	b, err := readPrivateFile(m.settingsPath(), 64<<10)
	if err != nil {
		def.ExtraPublicKeys = []string{}
		return def
	}
	var s Settings
	if json.Unmarshal(b, &s) != nil {
		def.ExtraPublicKeys = []string{}
		return def
	}
	if s.SourceURL == "" {
		s.SourceURL = def.SourceURL
	}
	if s.Channel != ChannelStable && s.Channel != ChannelPrerelease {
		s.Channel = def.Channel
	}
	if s.ExtraPublicKeys == nil {
		s.ExtraPublicKeys = []string{}
	}
	return s
}

func (m *Manager) loadCache() (Cache, bool) {
	var c Cache
	if m.cfg.DataDir == "" {
		return c, false
	}
	b, err := readPrivateFile(m.cachePath(), 4<<20)
	if err != nil || json.Unmarshal(b, &c) != nil {
		return c, false
	}
	return c, true
}

func (m *Manager) saveCache(c Cache) error {
	if m.cfg.DataDir == "" {
		return nil
	}
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return writePrivateAtomic(m.cachePath(), b)
}

func (m *Manager) LoadStatus() *JobStatus {
	if m.cfg.DataDir == "" {
		return nil
	}
	b, err := readPrivateFile(m.statusPath(), 512<<10)
	if err != nil {
		return nil
	}
	var s JobStatus
	if json.Unmarshal(b, &s) != nil {
		return nil
	}
	return &s
}

func (m *Manager) saveStatus(s *JobStatus) error {
	if m.cfg.DataDir == "" || s == nil {
		return nil
	}
	s.UpdatedAt = m.now()
	if len(s.Logs) > maxLogEntries {
		s.Logs = s.Logs[len(s.Logs)-maxLogEntries:]
	}
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return writePrivateAtomic(m.statusPath(), b)
}

func (m *Manager) LoadHistory() []HistoryEntry {
	if m.cfg.DataDir == "" {
		return []HistoryEntry{}
	}
	b, err := readPrivateFile(m.historyPath(), 512<<10)
	if err != nil {
		return []HistoryEntry{}
	}
	var list []HistoryEntry
	if json.Unmarshal(b, &list) != nil || list == nil {
		return []HistoryEntry{}
	}
	return list
}

func (m *Manager) appendHistory(entry HistoryEntry) error {
	if m.cfg.DataDir == "" {
		return nil
	}
	list := m.LoadHistory()
	list = append([]HistoryEntry{entry}, list...)
	if len(list) > maxHistoryEntries {
		list = list[:maxHistoryEntries]
	}
	b, err := json.Marshal(list)
	if err != nil {
		return err
	}
	return writePrivateAtomic(m.historyPath(), b)
}

func (m *Manager) LoadRollbackInfo() (*RollbackInfo, bool) {
	if m.cfg.DataDir == "" {
		return nil, false
	}
	b, err := readPrivateFile(m.rollbackPath(), 64<<10)
	if err != nil {
		return nil, false
	}
	var r RollbackInfo
	if json.Unmarshal(b, &r) != nil || r.BackupBinaryPath == "" {
		return nil, false
	}
	return &r, true
}

func (m *Manager) saveRollbackInfo(r RollbackInfo) error {
	if m.cfg.DataDir == "" {
		return nil
	}
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return writePrivateAtomic(m.rollbackPath(), b)
}

func WriteJobSpec(path string, spec JobSpec) error {
	b, err := json.Marshal(spec)
	if err != nil {
		return err
	}
	return writePrivateAtomic(path, b)
}

func ReadJobSpec(path string) (JobSpec, error) {
	var spec JobSpec
	b, err := readPrivateFile(path, 128<<10)
	if err != nil {
		return spec, err
	}
	if err := json.Unmarshal(b, &spec); err != nil {
		return spec, err
	}
	return spec, nil
}
