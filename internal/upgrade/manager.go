package upgrade

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"ds-panel/internal/backup"
	"ds-panel/internal/buildinfo"
	"ds-panel/internal/install"
	"ds-panel/internal/platform"
)

type BackupResult struct {
	ArchivePath   string
	ArchiveSHA256 string
	SchemaVersion int
}

type HealthStatus struct {
	Ready  bool
	Reason string
}

type Config struct {
	DataDir                 string
	KeyFile                 string
	BackupDir               string
	BinaryPath              string
	CurrentVersion          string
	OS                      string
	Arch                    string
	DefaultSourceURL        string
	DefaultChannel          string
	DefaultEnabled          bool
	BuiltinPublicKey        string
	EnvPublicKeys           []string
	AllowLocalTest          bool
	BackupKeyFile           string
	BackupPassphraseFile    string
	DBMigrationUser         string
	DBMigrationPasswordFile string
	DeployModeOverride      string
	SystemdService          string
	ReadyzURL               string
	ServerPID               int
	ServerBootID            string
	ServerArgs              []string
	ServerLaunchArgs        []string
	ServerWorkDir           string
	CacheTTL                time.Duration
	MinCheckInterval        time.Duration
	PauseWait               time.Duration
	HealthTimeout           time.Duration
	HealthPollInterval      time.Duration

	// Test and lifecycle hooks (nil in production -> default real implementations).
	Proxy            *platform.OutboundProxy
	AsyncRunner      func(spec JobSpec, jobFile string) error
	SmokeTestFunc    func(ctx context.Context, binaryPath string) error
	BackupFunc       func(ctx context.Context, outPath string) (BackupResult, error)
	MigrateFunc      func(ctx context.Context, binaryPath string) error
	RestartFunc      func(ctx context.Context, binaryPath string, rollback bool) error
	HealthCheckFunc  func(ctx context.Context) (HealthStatus, error)
	SchemaVersionFn  func(ctx context.Context) (int, error)
	AuditFunc        func(ctx context.Context, action, target, outcome string, meta map[string]any)
	Now              func() time.Time
	HelperBinaryPath string
	JobFilePath      string
}

type Manager struct {
	cfg Config
}

func NewManager(cfg Config) *Manager {
	return &Manager{cfg: cfg}
}

func ConfigFromEnv(store install.Store, readyzURL string, serverArgs []string) Config {
	enabled := true
	if v := strings.ToLower(strings.TrimSpace(os.Getenv("DS_UPGRADE_ENABLED"))); v == "false" || v == "0" {
		enabled = false
	}
	channel := strings.TrimSpace(os.Getenv("DS_UPGRADE_CHANNEL"))
	if channel != ChannelPrerelease {
		channel = ChannelStable
	}
	sourceURL := strings.TrimSpace(os.Getenv("DS_UPGRADE_SOURCE_URL"))
	if sourceURL == "" {
		sourceURL = DefaultSourceURL
	}
	backupKey := firstNonEmpty(os.Getenv("DS_BACKUP_KEY_FILE"), os.Getenv("BACKUP_KEY_FILE"))
	backupPass := firstNonEmpty(os.Getenv("DS_BACKUP_PASSPHRASE_FILE"), os.Getenv("BACKUP_PASSPHRASE_FILE"))
	allowLocal := strings.EqualFold(strings.TrimSpace(os.Getenv("DS_UPGRADE_ALLOW_LOCAL_TEST")), "true") ||
		strings.TrimSpace(os.Getenv("DS_UPGRADE_ALLOW_LOCAL_TEST")) == "1"

	var envKeys []string
	if rawKeys := os.Getenv("DS_UPGRADE_PUBLIC_KEYS"); rawKeys != "" {
		for _, part := range strings.FieldsFunc(rawKeys, func(r rune) bool { return r == ',' || r == '\n' || r == '\r' || r == ';' }) {
			if k := strings.TrimSpace(part); k != "" {
				envKeys = append(envKeys, k)
			}
		}
	}

	binPath, _ := resolveCurrentBinary()
	return Config{
		DataDir:                 store.Data,
		KeyFile:                 store.KeyFile,
		BackupDir:               strings.TrimSpace(os.Getenv("DS_UPGRADE_BACKUP_DIR")),
		BinaryPath:              binPath,
		CurrentVersion:          buildinfo.Current().Version,
		OS:                      runtime.GOOS,
		Arch:                    runtime.GOARCH,
		DefaultSourceURL:        sourceURL,
		DefaultChannel:          channel,
		DefaultEnabled:          enabled,
		BuiltinPublicKey:        buildinfo.ReleasePublicKey,
		EnvPublicKeys:           envKeys,
		AllowLocalTest:          allowLocal,
		BackupKeyFile:           backupKey,
		BackupPassphraseFile:    backupPass,
		DBMigrationUser:         strings.TrimSpace(os.Getenv("DS_DB_USER")),
		DBMigrationPasswordFile: strings.TrimSpace(os.Getenv("DS_DB_PASSWORD_FILE")),
		DeployModeOverride:      strings.TrimSpace(os.Getenv("DS_DEPLOY_MODE")),
		SystemdService:          strings.TrimSpace(os.Getenv("DS_SYSTEMD_SERVICE")),
		ReadyzURL:               readyzURL,
		ServerPID:               os.Getpid(),
		ServerArgs:              append([]string(nil), serverArgs...),
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func resolveCurrentBinary() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if realPath, err := filepath.EvalSymlinks(exe); err == nil {
		return realPath, nil
	}
	return exe, nil
}

func (m *Manager) now() time.Time {
	if m.cfg.Now != nil {
		return m.cfg.Now().UTC()
	}
	return time.Now().UTC()
}

func (m *Manager) CurrentBuildInfo() buildinfo.Info {
	info := buildinfo.Current()
	if v := strings.TrimSpace(m.cfg.CurrentVersion); v != "" {
		info.Version = v
	}
	if m.cfg.OS != "" {
		info.OS = m.cfg.OS
	}
	if m.cfg.Arch != "" {
		info.Arch = m.cfg.Arch
	}
	return info
}

func (m *Manager) RecordServerMeta() {
	if m.cfg.DataDir == "" || m.cfg.ReadyzURL == "" {
		return
	}
	bootID := ""
	launchArgs := m.cfg.ServerLaunchArgs
	workDir := m.cfg.ServerWorkDir
	if prev, ok := ReadServerMeta(m.cfg.DataDir); ok {
		if prev.PID == os.Getpid() {
			bootID = prev.BootID
		}
		if len(launchArgs) == 0 {
			launchArgs = prev.LaunchArgs
		}
		if workDir == "" {
			workDir = prev.WorkDir
		}
	}
	_ = WriteServerMeta(m.cfg.DataDir, ServerMeta{
		PID:        os.Getpid(),
		BootID:     bootID,
		BinaryPath: m.binaryPath(),
		Args:       m.cfg.ServerArgs,
		LaunchArgs: launchArgs,
		WorkDir:    workDir,
		ReadyzURL:  m.cfg.ReadyzURL,
		DeployMode: m.DetectDeployMode(),
	})
}

func (m *Manager) currentVersion() string {
	if strings.TrimSpace(m.cfg.CurrentVersion) != "" {
		return strings.TrimSpace(m.cfg.CurrentVersion)
	}
	return buildinfo.Current().Version
}

func (m *Manager) platform() (string, string) {
	osName := m.cfg.OS
	if osName == "" {
		osName = runtime.GOOS
	}
	archName := m.cfg.Arch
	if archName == "" {
		archName = runtime.GOARCH
	}
	return osName, archName
}

func (m *Manager) binaryPath() string {
	if m.cfg.BinaryPath != "" {
		return m.cfg.BinaryPath
	}
	p, _ := resolveCurrentBinary()
	return p
}

func (m *Manager) cacheTTL() time.Duration {
	if m.cfg.CacheTTL > 0 {
		return m.cfg.CacheTTL
	}
	return DefaultCacheTTL
}

func (m *Manager) minCheckInterval() time.Duration {
	if m.cfg.MinCheckInterval < 0 {
		return 0
	}
	if m.cfg.MinCheckInterval > 0 {
		return m.cfg.MinCheckInterval
	}
	return DefaultMinCheckInterval
}

func (m *Manager) pauseWait() time.Duration {
	if m.cfg.PauseWait > 0 {
		return m.cfg.PauseWait
	}
	if m.cfg.PauseWait < 0 {
		return 0
	}
	return 1500 * time.Millisecond
}

func (m *Manager) healthTimeout() time.Duration {
	if m.cfg.HealthTimeout > 0 {
		return m.cfg.HealthTimeout
	}
	return 30 * time.Second
}

func (m *Manager) healthPollInterval() time.Duration {
	if m.cfg.HealthPollInterval > 0 {
		return m.cfg.HealthPollInterval
	}
	return 500 * time.Millisecond
}

// DetectDeployMode identifies whether DS-Panel runs under Docker, systemd, or standalone.
func (m *Manager) DetectDeployMode() string {
	switch strings.ToLower(strings.TrimSpace(m.cfg.DeployModeOverride)) {
	case DeployModeDocker:
		return DeployModeDocker
	case DeployModeSystemd:
		return DeployModeSystemd
	case DeployModeStandalone:
		return DeployModeStandalone
	}
	if isDockerEnv() {
		return DeployModeDocker
	}
	if os.Getenv("INVOCATION_ID") != "" || os.Getenv("NOTIFY_SOCKET") != "" {
		return DeployModeSystemd
	}
	return DeployModeStandalone
}

func isDockerEnv() bool {
	for _, p := range []string{"/.dockerenv", "/run/.containerenv"} {
		if _, err := os.Stat(p); err == nil {
			return true
		}
	}
	if b, err := os.ReadFile("/proc/1/cgroup"); err == nil {
		s := string(b)
		if strings.Contains(s, "docker") || strings.Contains(s, "containerd") || strings.Contains(s, "kubepods") {
			return true
		}
	}
	return false
}

func (m *Manager) TrustedPublicKeys() []ed25519.PublicKey {
	settings := m.LoadSettings()
	var raw []string
	if k := strings.TrimSpace(m.cfg.BuiltinPublicKey); k != "" {
		raw = append(raw, k)
	}
	raw = append(raw, m.cfg.EnvPublicKeys...)
	raw = append(raw, settings.ExtraPublicKeys...)

	seen := make(map[string]bool)
	keys := make([]ed25519.PublicKey, 0, len(raw))
	for _, item := range raw {
		pub, err := ParsePublicKey(item)
		if err != nil {
			continue
		}
		k := string(pub)
		if seen[k] {
			continue
		}
		seen[k] = true
		keys = append(keys, pub)
	}
	return keys
}

func (m *Manager) resolveBackupKey() (keyFile, passFile string, ok bool) {
	checkFile := func(p string) bool {
		if p == "" {
			return false
		}
		info, err := os.Lstat(p)
		return err == nil && info.Mode().IsRegular() && info.Size() > 0 && info.Size() <= 4096
	}
	if checkFile(m.cfg.BackupKeyFile) {
		return m.cfg.BackupKeyFile, "", true
	}
	if checkFile(m.cfg.BackupPassphraseFile) {
		return "", m.cfg.BackupPassphraseFile, true
	}
	return "", "", false
}

func (m *Manager) hasMigrationCreds() bool {
	if strings.TrimSpace(m.cfg.DBMigrationUser) == "" || strings.TrimSpace(m.cfg.DBMigrationPasswordFile) == "" {
		return false
	}
	info, err := os.Lstat(m.cfg.DBMigrationPasswordFile)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > 4096 {
		return false
	}
	if m.cfg.DataDir != "" && m.cfg.KeyFile != "" {
		store := install.Store{Data: m.cfg.DataDir, KeyFile: m.cfg.KeyFile}
		if dbInfo, err := store.RuntimeDBInfo(); err == nil && dbInfo.User == m.cfg.DBMigrationUser {
			return false
		}
	}
	return true
}

func isDirWritable(dir string) bool {
	if dir == "" {
		return false
	}
	f, err := os.CreateTemp(dir, ".ds-upgrade-probe-*")
	if err != nil {
		return false
	}
	name := f.Name()
	f.Close()
	_ = os.Remove(name)
	return true
}

func (m *Manager) RuntimeInfo() RuntimeInfo {
	mode := m.DetectDeployMode()
	binPath := m.binaryPath()
	dirWritable := binPath != "" && isDirWritable(filepath.Dir(binPath))
	hasPubKey := len(m.TrustedPublicKeys()) > 0
	_, _, hasBackupKey := m.resolveBackupKey()
	hasMig := m.hasMigrationCreds()

	info := RuntimeInfo{
		DeployMode:        mode,
		CanSelfUpgrade:    true,
		HasPublicKey:      hasPubKey,
		HasBackupKey:      hasBackupKey,
		HasMigrationCreds: hasMig,
		BinaryDirWritable: dirWritable,
	}

	if rb, ok := m.LoadRollbackInfo(); ok {
		if _, err := os.Stat(rb.BackupBinaryPath); err == nil {
			info.CanRollback = true
			info.RollbackVersion = rb.PreviousVersion
		}
	}

	switch {
	case mode == DeployModeDocker:
		info.CanSelfUpgrade = false
		info.BlockReason = "docker_deployment"
		info.ManualGuidance = "Docker 部署不支持在容器内替换程序。请先在宿主机备份，再于 deploy/ 目录执行：docker compose stop app && docker compose pull（本地构建则改用 docker compose build app）&& docker compose -f docker-compose.yml -f install.yml run --rm --no-deps app migrate && docker compose up -d app"
	case backup.Paused(m.cfg.DataDir):
		info.CanSelfUpgrade = false
		info.BlockReason = "restore_paused"
		info.ManualGuidance = "站点处于恢复隔离状态，请先完成核对并执行 ds-panel restore --resume 后再升级。"
	case !dirWritable:
		info.CanSelfUpgrade = false
		info.BlockReason = "binary_dir_readonly"
		info.ManualGuidance = "当前程序所在目录不可写，请使用运维账号通过 SSH 执行 ds-panel upgrade，或手动下载校验后替换程序并重启服务。"
	case !hasPubKey:
		info.CanSelfUpgrade = false
		info.BlockReason = "no_trusted_public_key"
		info.ManualGuidance = "未配置受信任的发布公钥，已拒绝在线升级。正式发布包内置官方公钥；自建更新源请在下方设置额外可信公钥或配置 DS_UPGRADE_PUBLIC_KEYS。"
	case !hasBackupKey:
		info.CanSelfUpgrade = false
		info.BlockReason = "backup_key_required"
		info.ManualGuidance = "未配置备份加密密钥（DS_BACKUP_KEY_FILE / BACKUP_KEY_FILE 或 DS_BACKUP_PASSPHRASE_FILE / BACKUP_PASSPHRASE_FILE），升级前必须执行加密备份，不允许明文备份。"
	}
	return info
}

// SaveSettings validates and persists update source settings.
func (m *Manager) SaveSettings(in Settings) (Settings, error) {
	in.SourceURL = strings.TrimSpace(in.SourceURL)
	if in.SourceURL == "" {
		in.SourceURL = DefaultSourceURL
	}
	if in.Channel != ChannelStable && in.Channel != ChannelPrerelease {
		return Settings{}, ErrInvalidSettings
	}
	if _, _, err := ValidateSourceURL(in.SourceURL, m.cfg.AllowLocalTest); err != nil {
		return Settings{}, err
	}

	cleanedKeys := make([]string, 0, len(in.ExtraPublicKeys))
	seen := make(map[string]bool)
	for _, raw := range in.ExtraPublicKeys {
		k := strings.TrimSpace(raw)
		if k == "" {
			continue
		}
		if _, err := ParsePublicKey(k); err != nil {
			return Settings{}, ErrInvalidPublicKey
		}
		if seen[k] {
			continue
		}
		seen[k] = true
		cleanedKeys = append(cleanedKeys, k)
	}
	if len(cleanedKeys) > 10 {
		return Settings{}, ErrInvalidSettings
	}
	in.ExtraPublicKeys = cleanedKeys

	prev := m.LoadSettings()
	b, err := json.Marshal(in)
	if err != nil {
		return Settings{}, err
	}
	if err := writePrivateAtomic(m.settingsPath(), b); err != nil {
		return Settings{}, err
	}
	if prev.SourceURL != in.SourceURL {
		_ = os.Remove(m.cachePath())
	}
	return in, nil
}

type ApplyRequest struct {
	TargetVersion  string
	AllowDowngrade bool
	ActorID        string
	ActorEmail     string
	JobID          string
}

type RollbackRequest struct {
	Force      bool
	ActorID    string
	ActorEmail string
	JobID      string
}

func (m *Manager) checkPreFlight() error {
	rt := m.RuntimeInfo()
	if rt.CanSelfUpgrade {
		return nil
	}
	switch rt.BlockReason {
	case "docker_deployment":
		return ErrDockerDeployment
	case "restore_paused":
		return ErrRestorePaused
	case "binary_dir_readonly":
		return ErrBinaryDirReadOnly
	case "no_trusted_public_key":
		return ErrNoTrustedPublicKey
	case "backup_key_required":
		return ErrBackupKeyRequired
	default:
		return errors.New("upgrade_blocked")
	}
}

func (m *Manager) isLockedOrRunning() bool {
	lock, err := TryAcquireLock(m.lockPath())
	if err != nil {
		return true
	}
	lock.Release()
	if st := m.LoadStatus(); st != nil && st.State == "running" && st.HelperPID > 0 && processAlive(st.HelperPID) {
		return true
	}
	return false
}

// StartAsync validates pre-flight checks, writes a private job spec, copies the
// current binary to a helper path, and launches a detached helper process
// (`ds-panel upgrade --apply --job-file ...`) so replacing and restarting the
// main service never interrupts the upgrade or health check / rollback loop.
func (m *Manager) StartAsync(ctx context.Context, req ApplyRequest) (*JobStatus, error) {
	startLock, err := TryAcquireLock(m.startLockPath())
	if err != nil {
		return nil, ErrUpgradeInProgress
	}
	defer startLock.Release()

	if m.isLockedOrRunning() {
		return nil, ErrUpgradeInProgress
	}
	if err := m.checkPreFlight(); err != nil {
		return nil, err
	}

	target := strings.TrimSpace(req.TargetVersion)
	if target == "" {
		res, err := m.Check(ctx, false)
		if err != nil {
			return nil, err
		}
		if res.Latest == nil {
			return nil, ErrReleaseNotFound
		}
		target = res.Latest.Tag
	}
	isDowngrade, err := CheckUpgradeOrder(m.currentVersion(), target, req.AllowDowngrade)
	if err != nil {
		return nil, err
	}
	rel, err := m.findCachedRelease(ctx, target)
	if err != nil {
		return nil, err
	}
	targetOS, targetArch := m.platform()
	archive, checksums, sig := findReleaseAssets(rel, targetOS, targetArch)
	if archive == nil || checksums == nil || sig == nil {
		return nil, ErrAssetNotFound
	}

	jobID := req.JobID
	if jobID == "" {
		jobID = randomID()
	}
	binPath := m.binaryPath()
	helperPath := filepath.Join(upgradeDir(m.cfg.DataDir), ".ds-helper-"+jobID)
	if runtime.GOOS == "windows" {
		helperPath += ".exe"
	}
	if err := copyFileMode(binPath, helperPath, 0700); err != nil {
		return nil, fmt.Errorf("prepare upgrade helper: %w", err)
	}

	serverPID := m.cfg.ServerPID
	serverBootID := m.cfg.ServerBootID
	serverArgs := m.cfg.ServerArgs
	launchArgs := m.cfg.ServerLaunchArgs
	workDir := m.cfg.ServerWorkDir
	readyzURL := m.cfg.ReadyzURL
	if meta, ok := ReadServerMeta(m.cfg.DataDir); ok {
		if processAlive(meta.PID) {
			serverPID = meta.PID
			serverBootID = meta.BootID
			if len(meta.Args) > 0 {
				serverArgs = meta.Args
			}
			if meta.ReadyzURL != "" {
				readyzURL = meta.ReadyzURL
			}
		}
		if len(meta.LaunchArgs) > 0 {
			launchArgs = meta.LaunchArgs
		}
		if meta.WorkDir != "" {
			workDir = meta.WorkDir
		}
	}

	jobFile := filepath.Join(upgradeDir(m.cfg.DataDir), "job-"+jobID+".json")
	upgSettings := m.LoadSettings()
	spec := JobSpec{
		JobID:                jobID,
		Action:               "upgrade",
		TargetVersion:        rel.Tag,
		CurrentVersion:       m.currentVersion(),
		AllowDowngrade:       isDowngrade && req.AllowDowngrade,
		DataDir:              m.cfg.DataDir,
		KeyFile:              m.cfg.KeyFile,
		BackupDir:            m.cfg.BackupDir,
		BinaryPath:           binPath,
		HelperBinaryPath:     helperPath,
		DeployMode:           m.DetectDeployMode(),
		SystemdService:       m.cfg.SystemdService,
		ServerPID:            serverPID,
		ServerBootID:         serverBootID,
		ServerArgs:           serverArgs,
		ServerLaunchArgs:     launchArgs,
		ServerWorkDir:        workDir,
		ReadyzURL:            readyzURL,
		ActorID:              req.ActorID,
		ActorEmail:           req.ActorEmail,
		AllowLocalTest:       m.cfg.AllowLocalTest,
		SourceURL:            upgSettings.SourceURL,
		Channel:              upgSettings.Channel,
		CheckEnabled:         upgSettings.Enabled,
		BuiltinPublicKey:     m.cfg.BuiltinPublicKey,
		EnvPublicKeys:        m.cfg.EnvPublicKeys,
		BackupKeyFile:        m.cfg.BackupKeyFile,
		BackupPassphraseFile: m.cfg.BackupPassphraseFile,
		DBMigrationUser:      m.cfg.DBMigrationUser,
		DBMigrationPassFile:  m.cfg.DBMigrationPasswordFile,
	}
	if err := WriteJobSpec(jobFile, spec); err != nil {
		_ = os.Remove(helperPath)
		return nil, err
	}

	now := m.now()
	status := &JobStatus{
		ID:             jobID,
		Action:         "upgrade",
		State:          "running",
		FromVersion:    m.currentVersion(),
		ToVersion:      rel.Tag,
		AllowDowngrade: spec.AllowDowngrade,
		CurrentStep:    "download",
		Steps:          NewUpgradeSteps(),
		Logs: []LogEntry{{
			At:      now,
			Level:   "info",
			Step:    "download",
			Message: fmt.Sprintf("已启动升级任务：%s -> %s", m.currentVersion(), rel.Tag),
		}},
		StartedAt: now,
		UpdatedAt: now,
	}
	if err := m.saveStatus(status); err != nil {
		_ = os.Remove(helperPath)
		_ = os.Remove(jobFile)
		return nil, err
	}

	if m.cfg.AsyncRunner != nil {
		if err := m.cfg.AsyncRunner(spec, jobFile); err != nil {
			_ = os.Remove(helperPath)
			_ = os.Remove(jobFile)
			status.State = "failed"
			status.Error = err.Error()
			fin := m.now()
			status.FinishedAt = &fin
			_ = m.saveStatus(status)
			return nil, err
		}
		return status, nil
	}

	cmd := exec.Command(helperPath, "upgrade", "--apply", "--job-file", jobFile)
	cmd.Env = os.Environ()
	detachCmd(cmd)
	if err := cmd.Start(); err != nil {
		_ = os.Remove(helperPath)
		_ = os.Remove(jobFile)
		status.State = "failed"
		status.Error = "无法启动独立升级辅助进程"
		fin := m.now()
		status.FinishedAt = &fin
		_ = m.saveStatus(status)
		return nil, err
	}
	status.HelperPID = cmd.Process.Pid
	_ = cmd.Process.Release()
	_ = m.saveStatus(status)
	return status, nil
}

// StartRollbackAsync spawns the detached helper process to perform a rollback.
func (m *Manager) StartRollbackAsync(_ context.Context, req RollbackRequest) (*JobStatus, error) {
	startLock, err := TryAcquireLock(m.startLockPath())
	if err != nil {
		return nil, ErrUpgradeInProgress
	}
	defer startLock.Release()

	if m.isLockedOrRunning() {
		return nil, ErrUpgradeInProgress
	}
	if m.DetectDeployMode() == DeployModeDocker {
		return nil, ErrDockerDeployment
	}
	rb, ok := m.LoadRollbackInfo()
	if !ok {
		return nil, ErrNoRollbackTarget
	}
	if _, err := os.Stat(rb.BackupBinaryPath); err != nil {
		return nil, ErrNoRollbackTarget
	}
	if !isDirWritable(filepath.Dir(rb.BinaryPath)) {
		return nil, ErrBinaryDirReadOnly
	}

	jobID := req.JobID
	if jobID == "" {
		jobID = randomID()
	}
	binPath := m.binaryPath()
	helperPath := filepath.Join(upgradeDir(m.cfg.DataDir), ".ds-helper-"+jobID)
	if runtime.GOOS == "windows" {
		helperPath += ".exe"
	}
	if err := copyFileMode(binPath, helperPath, 0700); err != nil {
		return nil, err
	}

	serverPID := m.cfg.ServerPID
	serverBootID := m.cfg.ServerBootID
	serverArgs := m.cfg.ServerArgs
	launchArgs := m.cfg.ServerLaunchArgs
	workDir := m.cfg.ServerWorkDir
	readyzURL := m.cfg.ReadyzURL
	if meta, ok := ReadServerMeta(m.cfg.DataDir); ok {
		if processAlive(meta.PID) {
			serverPID = meta.PID
			serverBootID = meta.BootID
			if len(meta.Args) > 0 {
				serverArgs = meta.Args
			}
			if meta.ReadyzURL != "" {
				readyzURL = meta.ReadyzURL
			}
		}
		if len(meta.LaunchArgs) > 0 {
			launchArgs = meta.LaunchArgs
		}
		if meta.WorkDir != "" {
			workDir = meta.WorkDir
		}
	}

	jobFile := filepath.Join(upgradeDir(m.cfg.DataDir), "job-"+jobID+".json")
	spec := JobSpec{
		JobID:            jobID,
		Action:           "rollback",
		TargetVersion:    rb.PreviousVersion,
		CurrentVersion:   m.currentVersion(),
		Force:            req.Force,
		DataDir:          m.cfg.DataDir,
		KeyFile:          m.cfg.KeyFile,
		BinaryPath:       rb.BinaryPath,
		HelperBinaryPath: helperPath,
		DeployMode:       m.DetectDeployMode(),
		SystemdService:   m.cfg.SystemdService,
		ServerPID:        serverPID,
		ServerBootID:     serverBootID,
		ServerArgs:       serverArgs,
		ServerLaunchArgs: launchArgs,
		ServerWorkDir:    workDir,
		ReadyzURL:        readyzURL,
		ActorID:          req.ActorID,
		ActorEmail:       req.ActorEmail,
	}
	if err := WriteJobSpec(jobFile, spec); err != nil {
		_ = os.Remove(helperPath)
		return nil, err
	}

	now := m.now()
	status := &JobStatus{
		ID:          jobID,
		Action:      "rollback",
		State:       "running",
		FromVersion: m.currentVersion(),
		ToVersion:   rb.PreviousVersion,
		CurrentStep: "verify",
		Steps:       NewRollbackSteps(),
		Logs: []LogEntry{{
			At:      now,
			Level:   "info",
			Step:    "verify",
			Message: fmt.Sprintf("已启动回滚任务：%s -> %s", m.currentVersion(), rb.PreviousVersion),
		}},
		StartedAt: now,
		UpdatedAt: now,
	}
	if err := m.saveStatus(status); err != nil {
		_ = os.Remove(helperPath)
		_ = os.Remove(jobFile)
		return nil, err
	}

	if m.cfg.AsyncRunner != nil {
		if err := m.cfg.AsyncRunner(spec, jobFile); err != nil {
			_ = os.Remove(helperPath)
			_ = os.Remove(jobFile)
			status.State = "failed"
			status.Error = err.Error()
			fin := m.now()
			status.FinishedAt = &fin
			_ = m.saveStatus(status)
			return nil, err
		}
		return status, nil
	}

	cmd := exec.Command(helperPath, "upgrade", "--apply", "--job-file", jobFile)
	cmd.Env = os.Environ()
	detachCmd(cmd)
	if err := cmd.Start(); err != nil {
		_ = os.Remove(helperPath)
		_ = os.Remove(jobFile)
		status.State = "failed"
		status.Error = "无法启动回滚辅助进程"
		fin := m.now()
		status.FinishedAt = &fin
		_ = m.saveStatus(status)
		return nil, err
	}
	status.HelperPID = cmd.Process.Pid
	_ = cmd.Process.Release()
	_ = m.saveStatus(status)
	return status, nil
}

// ManagerFromJobSpec builds a Manager inside the detached helper process.
func ManagerFromJobSpec(spec JobSpec, jobFilePath string) *Manager {
	channel := ChannelStable
	if os.Getenv("DS_UPGRADE_CHANNEL") == ChannelPrerelease {
		channel = ChannelPrerelease
	}
	if spec.Channel == ChannelStable || spec.Channel == ChannelPrerelease {
		channel = spec.Channel
	}
	sourceURL := firstNonEmpty(spec.SourceURL, os.Getenv("DS_UPGRADE_SOURCE_URL"), DefaultSourceURL)
	return NewManager(Config{
		DataDir:                 spec.DataDir,
		KeyFile:                 spec.KeyFile,
		BackupDir:               spec.BackupDir,
		BinaryPath:              spec.BinaryPath,
		CurrentVersion:          spec.CurrentVersion,
		OS:                      runtime.GOOS,
		Arch:                    runtime.GOARCH,
		DefaultSourceURL:        sourceURL,
		DefaultChannel:          channel,
		DefaultEnabled:          spec.CheckEnabled,
		BuiltinPublicKey:        spec.BuiltinPublicKey,
		EnvPublicKeys:           spec.EnvPublicKeys,
		AllowLocalTest:          spec.AllowLocalTest,
		BackupKeyFile:           spec.BackupKeyFile,
		BackupPassphraseFile:    spec.BackupPassphraseFile,
		DBMigrationUser:         spec.DBMigrationUser,
		DBMigrationPasswordFile: spec.DBMigrationPassFile,
		DeployModeOverride:      spec.DeployMode,
		SystemdService:          spec.SystemdService,
		ReadyzURL:               spec.ReadyzURL,
		ServerPID:               spec.ServerPID,
		ServerBootID:            spec.ServerBootID,
		ServerArgs:              spec.ServerArgs,
		ServerLaunchArgs:        spec.ServerLaunchArgs,
		ServerWorkDir:           spec.ServerWorkDir,
		HelperBinaryPath:        spec.HelperBinaryPath,
		JobFilePath:             jobFilePath,
	})
}

func (m *Manager) setStep(st *JobStatus, key, state, msg string) {
	now := m.now()
	st.CurrentStep = key
	for i := range st.Steps {
		if st.Steps[i].Key == key {
			if state == "running" && st.Steps[i].StartedAt == nil {
				t := now
				st.Steps[i].StartedAt = &t
			}
			if state == "done" || state == "skipped" || state == "failed" || state == "rolled_back" {
				t := now
				st.Steps[i].FinishedAt = &t
			}
			st.Steps[i].State = state
			if msg != "" {
				st.Steps[i].Message = msg
			}
			break
		}
	}
	_ = m.saveStatus(st)
}

func (m *Manager) appendLog(st *JobStatus, level, step, msg string) {
	st.Logs = append(st.Logs, LogEntry{
		At:      m.now(),
		Level:   level,
		Step:    step,
		Message: msg,
	})
	_ = m.saveStatus(st)
}

// Apply executes the complete synchronous upgrade workflow (used directly by
// CLI `ds-panel upgrade` and by the detached helper `ds-panel upgrade --apply`).
func (m *Manager) Apply(ctx context.Context, req ApplyRequest) (*JobStatus, error) {
	if m.cfg.HelperBinaryPath != "" {
		defer os.Remove(m.cfg.HelperBinaryPath)
	}
	if m.cfg.JobFilePath != "" {
		defer os.Remove(m.cfg.JobFilePath)
	}

	lock, err := TryAcquireLock(m.lockPath())
	if err != nil {
		return nil, ErrUpgradeInProgress
	}
	defer lock.Release()
	defer func() { _ = ClearPaused(m.cfg.DataDir) }()

	jobID := req.JobID
	if jobID == "" {
		jobID = randomID()
	}
	startTime := m.now()
	status := &JobStatus{
		ID:          jobID,
		Action:      "upgrade",
		State:       "running",
		FromVersion: m.currentVersion(),
		ToVersion:   strings.TrimSpace(req.TargetVersion),
		CurrentStep: "download",
		Steps:       NewUpgradeSteps(),
		Logs:        []LogEntry{},
		HelperPID:   os.Getpid(),
		StartedAt:   startTime,
		UpdatedAt:   startTime,
	}

	finish := func(state, errMsg, guidance string, retErr error) (*JobStatus, error) {
		fin := m.now()
		status.State = state
		status.Error = errMsg
		status.Guidance = guidance
		status.FinishedAt = &fin
		_ = m.saveStatus(status)
		_ = m.appendHistory(HistoryEntry{
			ID:            status.ID,
			Action:        status.Action,
			FromVersion:   status.FromVersion,
			ToVersion:     status.ToVersion,
			State:         status.State,
			BackupArchive: status.BackupArchive,
			Error:         status.Error,
			Guidance:      status.Guidance,
			Actor:         req.ActorEmail,
			StartedAt:     status.StartedAt,
			FinishedAt:    fin,
			DurationMs:    fin.Sub(status.StartedAt).Milliseconds(),
		})
		auditAction := "upgrade.complete"
		auditOutcome := "success"
		switch state {
		case "rolled_back":
			auditAction = "upgrade.rollback"
			auditOutcome = "failure"
		case "failed":
			auditAction = "upgrade.fail"
			auditOutcome = "failure"
		case "migration_required":
			auditAction = "upgrade.migration_required"
			auditOutcome = "success"
		}
		m.writeAudit(ctx, auditAction, status.ToVersion, auditOutcome, map[string]any{
			"jobId":          status.ID,
			"fromVersion":    status.FromVersion,
			"toVersion":      status.ToVersion,
			"state":          status.State,
			"allowDowngrade": status.AllowDowngrade,
		})
		return status, retErr
	}

	m.appendLog(status, "info", "download", fmt.Sprintf("开始升级：%s -> %s", status.FromVersion, targetDisplay(status.ToVersion)))
	if err := m.checkPreFlight(); err != nil {
		m.setStep(status, "download", "failed", "升级前置检查未通过")
		m.appendLog(status, "error", "download", "升级前置检查未通过，请检查部署方式、目录权限、公钥与备份密钥配置")
		return finish("failed", mapUpgradeMessage(err), "", err)
	}
	target := strings.TrimSpace(req.TargetVersion)
	if target == "" {
		res, err := m.Check(ctx, false)
		if err != nil || res.Latest == nil {
			if err == nil {
				err = ErrReleaseNotFound
			}
			m.setStep(status, "download", "failed", "未获取到可用目标版本")
			return finish("failed", "未找到可用发布版本", "", err)
		}
		target = res.Latest.Tag
	}
	status.ToVersion = target
	isDowngrade, err := CheckUpgradeOrder(m.currentVersion(), target, req.AllowDowngrade)
	if err != nil {
		m.setStep(status, "download", "failed", "目标版本不符合升级顺序")
		m.appendLog(status, "error", "download", "目标版本校验未通过："+mapUpgradeMessage(err))
		return finish("failed", mapUpgradeMessage(err), "", err)
	}
	status.AllowDowngrade = isDowngrade && req.AllowDowngrade

	// Step 1: Download release artifacts.
	m.setStep(status, "download", "running", "获取版本与下载产物")
	rel, err := m.findCachedRelease(ctx, target)
	if err != nil {
		m.setStep(status, "download", "failed", "未找到目标版本")
		m.appendLog(status, "error", "download", "未在更新源中找到目标版本 "+target)
		return finish("failed", "未找到目标版本", "", err)
	}
	status.ToVersion = rel.Tag
	targetOS, targetArch := m.platform()
	archiveAsset, checksumsAsset, sigAsset := findReleaseAssets(rel, targetOS, targetArch)
	if archiveAsset == nil {
		m.setStep(status, "download", "failed", "缺少当前架构的安装包")
		m.appendLog(status, "error", "download", fmt.Sprintf("未找到适用于 %s/%s 的安装包", targetOS, targetArch))
		return finish("failed", "缺少当前系统架构的安装包", "", ErrAssetNotFound)
	}
	if checksumsAsset == nil || sigAsset == nil {
		m.setStep(status, "download", "failed", "缺少校验和或签名文件")
		m.appendLog(status, "error", "download", "发布版本缺少 checksums.txt 或 checksums.txt.sig，拒绝升级")
		return finish("failed", "缺少 checksums.txt 或 checksums.txt.sig", "", ErrAssetNotFound)
	}

	stageDir := filepath.Join(upgradeDir(m.cfg.DataDir), ".ds-stage-"+jobID)
	if err := os.MkdirAll(stageDir, 0700); err != nil {
		m.setStep(status, "download", "failed", "无法创建临时目录")
		return finish("failed", "无法创建升级暂存目录", "", err)
	}
	defer os.RemoveAll(stageDir)

	checksumsPath := filepath.Join(stageDir, "checksums.txt")
	sigPath := filepath.Join(stageDir, "checksums.txt.sig")
	archivePath := filepath.Join(stageDir, archiveAsset.Name)

	m.appendLog(status, "info", "download", "正在下载 checksums.txt 与签名文件")
	if err := m.downloadFile(ctx, checksumsAsset.DownloadURL, checksumsPath, 1<<20); err != nil {
		m.setStep(status, "download", "failed", "下载 checksums.txt 失败")
		m.appendLog(status, "error", "download", "下载 checksums.txt 失败："+err.Error())
		return finish("failed", "下载校验和文件失败", "", err)
	}
	if err := m.downloadFile(ctx, sigAsset.DownloadURL, sigPath, 64<<10); err != nil {
		m.setStep(status, "download", "failed", "下载签名文件失败")
		m.appendLog(status, "error", "download", "下载 checksums.txt.sig 失败："+err.Error())
		return finish("failed", "下载签名文件失败", "", err)
	}
	m.appendLog(status, "info", "download", "正在下载安装包 "+archiveAsset.Name)
	if err := m.downloadFile(ctx, archiveAsset.DownloadURL, archivePath, platform.DefaultMaxDownloadBytes); err != nil {
		m.setStep(status, "download", "failed", "下载安装包失败")
		m.appendLog(status, "error", "download", "下载安装包失败："+err.Error())
		return finish("failed", "下载安装包失败", "", err)
	}
	m.setStep(status, "download", "done", "已下载 "+archiveAsset.Name)

	// Step 2: Verify Ed25519 signature, SHA256 checksum, extract and smoke-test binary.
	m.setStep(status, "verify", "running", "校验 Ed25519 签名与 SHA256")
	pubKeys := m.TrustedPublicKeys()
	if len(pubKeys) == 0 {
		m.setStep(status, "verify", "failed", "未配置受信任公钥")
		m.appendLog(status, "error", "verify", "未配置受信任的发布公钥，已中止升级")
		return finish("failed", "未配置受信任的发布公钥", "", ErrNoTrustedPublicKey)
	}
	checksumsRaw, err := os.ReadFile(checksumsPath)
	if err != nil {
		m.setStep(status, "verify", "failed", "读取 checksums.txt 失败")
		return finish("failed", "读取校验和文件失败", "", err)
	}
	sigRaw, err := os.ReadFile(sigPath)
	if err != nil {
		m.setStep(status, "verify", "failed", "读取签名文件失败")
		return finish("failed", "读取签名文件失败", "", err)
	}
	if err := VerifyChecksumsSignature(checksumsRaw, string(sigRaw), pubKeys); err != nil {
		m.setStep(status, "verify", "failed", "Ed25519 签名校验失败")
		m.appendLog(status, "error", "verify", "checksums.txt 签名校验未通过，已拒绝安装")
		return finish("failed", "发布签名校验失败，已中止升级", "", err)
	}
	m.appendLog(status, "info", "verify", "Ed25519 签名校验通过")

	checksums, err := ParseChecksums(checksumsRaw)
	if err != nil {
		m.setStep(status, "verify", "failed", "解析 checksums.txt 失败")
		return finish("failed", "解析校验和清单失败", "", err)
	}
	expectedSum, ok := checksums[archiveAsset.Name]
	if !ok {
		m.setStep(status, "verify", "failed", "校验清单中缺少安装包哈希")
		m.appendLog(status, "error", "verify", "checksums.txt 中未找到 "+archiveAsset.Name)
		return finish("failed", "校验清单缺少目标文件记录", "", ErrChecksumMissing)
	}
	if err := VerifyFileSHA256(archivePath, expectedSum); err != nil {
		m.setStep(status, "verify", "failed", "SHA256 校验失败")
		m.appendLog(status, "error", "verify", "安装包 SHA256 与签名清单不一致，已中止升级")
		return finish("failed", "安装包 SHA256 校验失败，已中止升级", "", err)
	}
	m.appendLog(status, "info", "verify", "SHA256 校验通过")

	extractedName := "ds-panel"
	if targetOS == "windows" {
		extractedName = "ds-panel.exe"
	}
	extractedBin := filepath.Join(stageDir, extractedName)
	if err := ExtractBinary(archivePath, extractedBin, targetOS); err != nil {
		m.setStep(status, "verify", "failed", "解压程序失败")
		m.appendLog(status, "error", "verify", "安装包格式异常或缺少可执行文件")
		return finish("failed", "解压安装包失败", "", err)
	}
	if err := m.smokeTestBinary(ctx, extractedBin); err != nil {
		m.setStep(status, "verify", "failed", "新程序自检失败")
		m.appendLog(status, "error", "verify", "新版本可执行文件运行 version 自检失败")
		return finish("failed", "新程序自检失败，已中止升级", "", err)
	}
	m.setStep(status, "verify", "done", "签名、SHA256 与自检通过")

	// Step 3: Encrypted pre-upgrade backup.
	m.setStep(status, "backup", "running", "执行升级前加密备份")
	backupOutPath, err := m.nextBackupPath(status.FromVersion, status.ToVersion)
	if err != nil {
		m.setStep(status, "backup", "failed", "无法确定备份输出目录")
		m.appendLog(status, "error", "backup", err.Error())
		return finish("failed", "备份目录不可用，请检查 DS_UPGRADE_BACKUP_DIR", "", err)
	}
	bkpRes, err := m.runBackup(ctx, backupOutPath)
	if err != nil {
		m.setStep(status, "backup", "failed", "加密备份失败")
		m.appendLog(status, "error", "backup", "升级前加密备份失败，已中止升级："+err.Error())
		return finish("failed", "升级前加密备份失败，未修改当前程序", "", err)
	}
	status.BackupArchive = filepath.Base(bkpRes.ArchivePath)
	m.appendLog(status, "info", "backup", "已完成加密备份："+status.BackupArchive)
	m.setStep(status, "backup", "done", status.BackupArchive)

	prevSchemaVersion := bkpRes.SchemaVersion
	if prevSchemaVersion == 0 {
		prevSchemaVersion, _ = m.currentSchemaVersion(ctx)
	}

	// Step 4: Pause background workers.
	m.setStep(status, "pause", "running", "暂停后台任务")
	if err := SetPaused(m.cfg.DataDir, "upgrade:"+status.ToVersion); err != nil {
		m.setStep(status, "pause", "failed", "写入暂停标记失败")
		return finish("failed", "无法暂停后台任务", "", err)
	}
	if w := m.pauseWait(); w > 0 {
		select {
		case <-ctx.Done():
			return finish("failed", "升级已取消", "", ctx.Err())
		case <-time.After(w):
		}
	}
	m.appendLog(status, "info", "pause", "后台任务与回调已暂停")
	m.setStep(status, "pause", "done", "已暂停后台任务")

	// Step 5: Atomic binary replacement + save previous binary for rollback.
	m.setStep(status, "replace", "running", "备份旧程序并原子替换")
	binPath := m.binaryPath()
	prevBinPath := binPath + ".prev"
	if err := copyFileMode(binPath, prevBinPath, 0755); err != nil {
		m.setStep(status, "replace", "failed", "无法保存回滚程序副本")
		m.appendLog(status, "error", "replace", "备份当前可执行文件失败："+err.Error())
		return finish("failed", "保存旧版本程序失败，已中止升级", "", err)
	}
	prevBinHash, err := FileSHA256(prevBinPath)
	if err != nil {
		m.setStep(status, "replace", "failed", "计算旧程序校验值失败")
		return finish("failed", "计算旧程序校验值失败", "", err)
	}
	rbInfo := RollbackInfo{
		PreviousVersion:       status.FromVersion,
		TargetVersion:         status.ToVersion,
		BinaryPath:            binPath,
		BackupBinaryPath:      prevBinPath,
		PreviousBinarySHA256:  prevBinHash,
		BackupArchivePath:     bkpRes.ArchivePath,
		BackupArchiveSHA256:   bkpRes.ArchiveSHA256,
		PreviousSchemaVersion: prevSchemaVersion,
		CreatedAt:             m.now(),
	}
	_ = m.saveRollbackInfo(rbInfo)

	stagedSameDir := filepath.Join(filepath.Dir(binPath), ".ds-panel.new."+jobID)
	if runtime.GOOS == "windows" {
		stagedSameDir += ".exe"
	}
	if err := copyFileMode(extractedBin, stagedSameDir, 0755); err != nil {
		m.setStep(status, "replace", "failed", "写入新程序临时文件失败")
		return finish("failed", "写入新程序临时文件失败", "", err)
	}
	if err := atomicReplaceBinary(stagedSameDir, binPath); err != nil {
		_ = os.Remove(stagedSameDir)
		m.setStep(status, "replace", "failed", "原子替换失败")
		m.appendLog(status, "error", "replace", "原子替换程序失败："+err.Error())
		return finish("failed", "替换可执行文件失败", "", err)
	}
	m.appendLog(status, "info", "replace", "已完成程序原子替换，并保留上一版本用于回滚")
	m.setStep(status, "replace", "done", "已替换程序")

	// Helper closure for rolling back binary (and restarting if already restarted).
	restorePreviousBinary := func() error {
		tmpRestore := filepath.Join(filepath.Dir(binPath), ".ds-panel.rollback."+jobID)
		if runtime.GOOS == "windows" {
			tmpRestore += ".exe"
		}
		if err := copyFileMode(prevBinPath, tmpRestore, 0755); err != nil {
			return err
		}
		if err := atomicReplaceBinary(tmpRestore, binPath); err != nil {
			_ = os.Remove(tmpRestore)
			return err
		}
		return nil
	}

	// Step 6: Database migration (if separate migration credentials are available).
	m.setStep(status, "migrate", "running", "检查数据库迁移")
	migrateSkipped := false
	ranMigration := false
	if m.cfg.MigrateFunc != nil || m.hasMigrationCreds() {
		ranMigration = true
		m.appendLog(status, "info", "migrate", "检测到独立迁移凭据，正在使用新程序执行数据库迁移")
		if err := m.runMigration(ctx, binPath); err != nil {
			m.setStep(status, "migrate", "failed", "数据库迁移失败")
			m.appendLog(status, "error", "migrate", "数据库迁移失败，正在回滚至上一版本程序")
			_ = ClearPaused(m.cfg.DataDir)
			guidance := restoreBackupGuidance(bkpRes.ArchivePath)
			if rerr := restorePreviousBinary(); rerr != nil {
				m.appendLog(status, "error", "migrate", "回滚旧程序失败："+rerr.Error())
				return finish("failed", "数据库迁移失败且程序回滚失败", guidance, err)
			}
			m.setStep(status, "replace", "rolled_back", "已回滚旧程序")
			m.appendLog(status, "warn", "migrate", "已自动回滚至上一版本程序；迁移事务已回滚，如数据库状态异常请使用升级前加密备份恢复。")
			return finish("rolled_back", "数据库迁移失败，已自动回滚程序", guidance, err)
		}
		m.appendLog(status, "info", "migrate", "数据库迁移完成")
		m.setStep(status, "migrate", "done", "迁移完成")
	} else {
		migrateSkipped = true
		m.appendLog(status, "warn", "migrate", "未配置独立迁移凭据（DS_DB_USER / DS_DB_PASSWORD_FILE），已跳过自动数据库迁移。若新版本要求更高数据库结构，服务重启后将进入维护模式，请在主机执行 ds-panel migrate。")
		m.setStep(status, "migrate", "skipped", "未配置迁移凭据，已跳过")
	}

	// Clear upgrade pause marker before restarting so /readyz can report ready.
	_ = ClearPaused(m.cfg.DataDir)

	// Step 7: Restart service.
	hasRunningServer := m.cfg.RestartFunc != nil || (m.cfg.ServerPID > 0 && processAlive(m.cfg.ServerPID))
	if !hasRunningServer {
		m.setStep(status, "restart", "skipped", "未检测到运行中的服务进程")
		m.setStep(status, "healthcheck", "skipped", "离线升级跳过健康检查")
		m.appendLog(status, "info", "restart", "程序已替换完成；未检测到运行中的服务进程，请按部署方式启动服务。")
		return finish("succeeded", "", "", nil)
	}

	oldBootID := m.cfg.ServerBootID
	if oldBootID == "" {
		if meta, ok := ReadServerMeta(m.cfg.DataDir); ok {
			oldBootID = meta.BootID
		}
	}

	m.setStep(status, "restart", "running", "正在重启服务")
	if err := m.restartService(ctx, binPath, false); err != nil {
		m.setStep(status, "restart", "failed", "重启失败")
		m.appendLog(status, "error", "restart", "重启服务失败，开始自动回滚："+err.Error())
		return m.performAutoRollback(ctx, status, restorePreviousBinary, prevSchemaVersion, ranMigration, bkpRes.ArchivePath, finish, err)
	}
	m.appendLog(status, "info", "restart", "已向服务发送重启指令")
	m.setStep(status, "restart", "done", "已触发重启")

	// Step 8: Post-restart /readyz health check.
	m.setStep(status, "healthcheck", "running", "等待服务恢复并校验 /readyz")
	hs, hcErr := m.waitForHealth(ctx, oldBootID)
	if hcErr == nil && hs.Ready {
		m.appendLog(status, "info", "healthcheck", "/readyz 健康检查通过，升级成功")
		m.setStep(status, "healthcheck", "done", "/readyz 返回正常")
		return finish("succeeded", "", "", nil)
	}
	if hcErr == nil && hs.Reason == "migration_required" && migrateSkipped {
		m.appendLog(status, "warn", "healthcheck", "新版本已启动并进入维护模式，等待执行数据库迁移。")
		m.setStep(status, "healthcheck", "done", "已启动，等待执行 migrate")
		guidance := fmt.Sprintf("新版本程序已启动但需要更新数据库结构。请在主机使用迁移账号执行：DS_DB_USER=<迁移账号> DS_DB_PASSWORD_FILE=<口令文件> %s migrate --data %s --key-file %s", binPath, m.cfg.DataDir, m.cfg.KeyFile)
		return finish("migration_required", "", guidance, nil)
	}

	// Health check failed -> automatic rollback!
	failReason := "健康检查超时或返回异常"
	if hs.Reason != "" {
		failReason = "健康检查失败：" + hs.Reason
	} else if hcErr != nil {
		if strings.Contains(hcErr.Error(), "connection refused") {
			failReason = "健康检查失败：服务未响应（连接被拒绝）"
		} else {
			failReason = "健康检查失败：服务未响应或请求超时"
		}
	}
	m.setStep(status, "healthcheck", "failed", failReason)
	m.appendLog(status, "error", "healthcheck", failReason+"，正在自动回滚至 "+status.FromVersion)
	return m.performAutoRollback(ctx, status, restorePreviousBinary, prevSchemaVersion, ranMigration, bkpRes.ArchivePath, finish, errors.New(failReason))
}

func (m *Manager) performAutoRollback(
	ctx context.Context,
	status *JobStatus,
	restorePreviousBinary func() error,
	prevSchemaVersion int,
	ranMigration bool,
	backupArchivePath string,
	finish func(state, errMsg, guidance string, retErr error) (*JobStatus, error),
	cause error,
) (*JobStatus, error) {
	if err := restorePreviousBinary(); err != nil {
		m.appendLog(status, "error", "healthcheck", "自动回滚替换旧程序失败："+err.Error())
		return finish("failed", "升级健康检查失败，且自动回滚失败", restoreBackupGuidance(backupArchivePath), cause)
	}
	m.setStep(status, "replace", "rolled_back", "已恢复旧程序")
	m.appendLog(status, "warn", "healthcheck", "已恢复上一版本可执行文件，正在重新拉起旧版本服务")

	oldBootID := ""
	if meta, ok := ReadServerMeta(m.cfg.DataDir); ok {
		oldBootID = meta.BootID
	}
	if err := m.restartService(ctx, m.binaryPath(), true); err != nil {
		m.appendLog(status, "error", "healthcheck", "重启旧版本服务失败："+err.Error())
	}
	rbHealth, rbErr := m.waitForHealth(ctx, oldBootID)

	schemaChanged := false
	if ranMigration && prevSchemaVersion > 0 {
		if curSchema, err := m.currentSchemaVersion(ctx); err == nil && curSchema > prevSchemaVersion {
			schemaChanged = true
		}
	}

	var guidance string
	if schemaChanged || (rbErr != nil || !rbHealth.Ready) {
		guidance = restoreBackupGuidance(backupArchivePath)
		if schemaChanged {
			m.appendLog(status, "warn", "healthcheck", "数据库结构已在新版本迁移中升级，旧版本程序可能不兼容当前结构，请按指引从升级前加密备份恢复。")
		} else {
			m.appendLog(status, "warn", "healthcheck", "旧版本重启后仍未就绪，请检查服务日志并视需要从升级前加密备份恢复。")
		}
	} else {
		m.appendLog(status, "info", "healthcheck", "已自动回滚至 "+status.FromVersion+"，服务 /readyz 恢复正常")
	}

	return finish("rolled_back", "新版本健康检查未通过，已自动回滚至 "+status.FromVersion, guidance, cause)
}

func targetDisplay(s string) string {
	if s == "" {
		return "latest"
	}
	return s
}

func mapUpgradeMessage(err error) string {
	switch {
	case errors.Is(err, ErrDockerDeployment):
		return "Docker 部署不支持容器内替换程序，请按镜像升级指引操作"
	case errors.Is(err, ErrBinaryDirReadOnly):
		return "程序所在目录不可写，请改用 SSH 或手动升级"
	case errors.Is(err, ErrNoTrustedPublicKey):
		return "未配置受信任的发布公钥，已拒绝升级"
	case errors.Is(err, ErrBackupKeyRequired):
		return "未配置备份加密密钥，不允许明文备份"
	case errors.Is(err, ErrRestorePaused):
		return "站点处于恢复隔离状态，请先完成恢复流程"
	case errors.Is(err, ErrAlreadyInstalled):
		return "目标版本与当前版本相同"
	case errors.Is(err, ErrDowngradeNotAllowed):
		return "目标版本低于当前版本，降级须显式确认"
	case errors.Is(err, ErrInvalidVersion):
		return "目标版本号格式无效"
	default:
		return "升级前置检查失败"
	}
}

func restoreBackupGuidance(archivePath string) string {
	name := archivePath
	if name == "" {
		name = "<升级前加密备份文件>"
	}
	return fmt.Sprintf("请先停止当前服务并核对升级后产生的交易，再按 docs/ops/backup-restore.md 从加密备份恢复到独立目录并校验：ds-panel restore --file %s --data <恢复数据目录> --passphrase-file <口令文件>（密钥文件加密则改用 --key-file <备份密钥文件>）--target-key-file <站点根密钥> --db-addr <IP:端口> --db-name <库名> --db-user <迁移账号> --db-password-file <口令文件> --db-runtime-user <运行账号> --db-runtime-password-file <口令文件>；核对后执行 ds-panel restore --resume 并切换服务。", name)
}

// Rollback restores the previously backed-up binary from rollback.json.
func (m *Manager) Rollback(ctx context.Context, req RollbackRequest) (*JobStatus, error) {
	if m.cfg.HelperBinaryPath != "" {
		defer os.Remove(m.cfg.HelperBinaryPath)
	}
	if m.cfg.JobFilePath != "" {
		defer os.Remove(m.cfg.JobFilePath)
	}

	lock, err := TryAcquireLock(m.lockPath())
	if err != nil {
		return nil, ErrUpgradeInProgress
	}
	defer lock.Release()
	defer func() { _ = ClearPaused(m.cfg.DataDir) }()

	jobID := req.JobID
	if jobID == "" {
		jobID = randomID()
	}
	startTime := m.now()
	status := &JobStatus{
		ID:          jobID,
		Action:      "rollback",
		State:       "running",
		FromVersion: m.currentVersion(),
		CurrentStep: "verify",
		Steps:       NewRollbackSteps(),
		Logs:        []LogEntry{},
		HelperPID:   os.Getpid(),
		StartedAt:   startTime,
		UpdatedAt:   startTime,
	}

	finish := func(state, errMsg, guidance string, retErr error) (*JobStatus, error) {
		fin := m.now()
		status.State = state
		status.Error = errMsg
		status.Guidance = guidance
		status.FinishedAt = &fin
		_ = m.saveStatus(status)
		_ = m.appendHistory(HistoryEntry{
			ID:            status.ID,
			Action:        "rollback",
			FromVersion:   status.FromVersion,
			ToVersion:     status.ToVersion,
			State:         status.State,
			BackupArchive: status.BackupArchive,
			Error:         status.Error,
			Guidance:      status.Guidance,
			Actor:         req.ActorEmail,
			StartedAt:     status.StartedAt,
			FinishedAt:    fin,
			DurationMs:    fin.Sub(status.StartedAt).Milliseconds(),
		})
		outcome := "success"
		if state != "succeeded" {
			outcome = "failure"
		}
		m.writeAudit(ctx, "upgrade.manual_rollback", status.ToVersion, outcome, map[string]any{
			"jobId":       status.ID,
			"fromVersion": status.FromVersion,
			"toVersion":   status.ToVersion,
			"state":       status.State,
		})
		return status, retErr
	}

	if m.DetectDeployMode() == DeployModeDocker {
		m.setStep(status, "verify", "failed", "Docker 部署不支持程序回滚")
		return finish("failed", "Docker 部署请通过镜像标签回滚", "", ErrDockerDeployment)
	}
	rb, ok := m.LoadRollbackInfo()
	if !ok {
		m.setStep(status, "verify", "failed", "未找到回滚记录")
		return finish("failed", "未找到可回滚的上一版本记录", "", ErrNoRollbackTarget)
	}
	status.ToVersion = rb.PreviousVersion
	status.BackupArchive = filepath.Base(rb.BackupArchivePath)
	if _, err := os.Stat(rb.BackupBinaryPath); err != nil {
		m.setStep(status, "verify", "failed", "回滚程序文件不存在")
		return finish("failed", "上一版本程序备份文件不存在", "", ErrNoRollbackTarget)
	}
	if !isDirWritable(filepath.Dir(rb.BinaryPath)) {
		m.setStep(status, "verify", "failed", "程序目录不可写")
		return finish("failed", "程序所在目录不可写", "", ErrBinaryDirReadOnly)
	}
	m.appendLog(status, "info", "verify", fmt.Sprintf("开始回滚：%s -> %s", status.FromVersion, rb.PreviousVersion))

	m.setStep(status, "verify", "running", "校验上一版本程序完整性与数据库结构兼容性")
	if rb.PreviousBinarySHA256 != "" {
		if err := VerifyFileSHA256(rb.BackupBinaryPath, rb.PreviousBinarySHA256); err != nil {
			m.setStep(status, "verify", "failed", "旧版本程序校验失败")
			return finish("failed", "回滚程序副本校验未通过", "", ErrChecksumMismatch)
		}
	}
	if rb.PreviousSchemaVersion > 0 && !req.Force {
		if curSchema, err := m.currentSchemaVersion(ctx); err == nil && curSchema > rb.PreviousSchemaVersion {
			guidance := restoreBackupGuidance(rb.BackupArchivePath)
			m.setStep(status, "verify", "failed", "数据库结构已升级，无法仅回滚程序")
			m.appendLog(status, "error", "verify", fmt.Sprintf("当前数据库结构版本（%d）高于回滚目标（%d），请先使用加密备份恢复数据库。", curSchema, rb.PreviousSchemaVersion))
			return finish("failed", "数据库结构高于旧版本要求，禁止仅回退程序", guidance, ErrSchemaRollback)
		}
	}
	m.setStep(status, "verify", "done", "校验通过")

	m.setStep(status, "pause", "running", "暂停后台任务")
	_ = SetPaused(m.cfg.DataDir, "rollback:"+rb.PreviousVersion)
	if w := m.pauseWait(); w > 0 {
		select {
		case <-ctx.Done():
			return finish("failed", "回滚已取消", "", ctx.Err())
		case <-time.After(w):
		}
	}
	m.setStep(status, "pause", "done", "已暂停后台任务")

	m.setStep(status, "replace", "running", "原子恢复旧版本程序")
	tmpRestore := filepath.Join(filepath.Dir(rb.BinaryPath), ".ds-panel.rollback."+jobID)
	if runtime.GOOS == "windows" {
		tmpRestore += ".exe"
	}
	if err := copyFileMode(rb.BackupBinaryPath, tmpRestore, 0755); err != nil {
		m.setStep(status, "replace", "failed", "复制旧版本失败")
		return finish("failed", "复制回滚程序失败", "", err)
	}
	if err := atomicReplaceBinary(tmpRestore, rb.BinaryPath); err != nil {
		_ = os.Remove(tmpRestore)
		m.setStep(status, "replace", "failed", "替换程序失败")
		return finish("failed", "替换回滚程序失败", "", err)
	}
	m.setStep(status, "replace", "done", "已恢复 "+rb.PreviousVersion)

	_ = ClearPaused(m.cfg.DataDir)

	hasRunningServer := m.cfg.RestartFunc != nil || (m.cfg.ServerPID > 0 && processAlive(m.cfg.ServerPID))
	if !hasRunningServer {
		m.setStep(status, "restart", "skipped", "未检测到运行中的服务")
		m.setStep(status, "healthcheck", "skipped", "离线回滚跳过健康检查")
		return finish("succeeded", "", "", nil)
	}

	oldBootID := m.cfg.ServerBootID
	if oldBootID == "" {
		if meta, ok := ReadServerMeta(m.cfg.DataDir); ok {
			oldBootID = meta.BootID
		}
	}
	m.setStep(status, "restart", "running", "重启服务")
	if err := m.restartService(ctx, rb.BinaryPath, true); err != nil {
		m.setStep(status, "restart", "failed", "重启失败")
		return finish("failed", "回滚后重启服务失败", restoreBackupGuidance(rb.BackupArchivePath), err)
	}
	m.setStep(status, "restart", "done", "已重启")

	m.setStep(status, "healthcheck", "running", "校验 /readyz")
	hs, hcErr := m.waitForHealth(ctx, oldBootID)
	if hcErr != nil || !hs.Ready {
		m.setStep(status, "healthcheck", "failed", "服务未就绪")
		return finish("failed", "回滚后健康检查未通过", restoreBackupGuidance(rb.BackupArchivePath), errors.New("rollback_health_failed"))
	}
	m.setStep(status, "healthcheck", "done", "/readyz 返回正常")
	m.appendLog(status, "info", "healthcheck", "回滚成功，服务恢复正常")
	return finish("succeeded", "", "", nil)
}

func (m *Manager) downloadFile(ctx context.Context, rawURL, destPath string, maxBytes int64) error {
	f, err := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	res, err := m.outboundProxy().Download(ctx, platform.DownloadRequest{
		URL: rawURL,
		Headers: map[string]string{
			"User-Agent": "DS-Panel/" + m.currentVersion(),
		},
		AllowLocal:     m.cfg.AllowLocalTest,
		AllowRedirects: true,
		MaxRedirects:   platform.MaxDownloadRedirects,
		MaxBytes:       maxBytes,
		Timeout:        2 * time.Minute,
	}, f)
	closeErr := f.Close()
	if err != nil {
		_ = os.Remove(destPath)
		return err
	}
	if closeErr != nil {
		_ = os.Remove(destPath)
		return closeErr
	}
	if res.StatusCode != http.StatusOK {
		_ = os.Remove(destPath)
		return fmt.Errorf("download returned HTTP %d", res.StatusCode)
	}
	return nil
}

func (m *Manager) smokeTestBinary(ctx context.Context, binPath string) error {
	if m.cfg.SmokeTestFunc != nil {
		return m.cfg.SmokeTestFunc(ctx, binPath)
	}
	tctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(tctx, binPath, "version")
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil {
		return err
	}
	if !strings.Contains(strings.ToLower(out.String()), "ds-panel") {
		return errors.New("unexpected version output")
	}
	return nil
}

func (m *Manager) nextBackupPath(fromVer, toVer string) (string, error) {
	dataAbs, err := filepath.Abs(m.cfg.DataDir)
	if err != nil {
		return "", err
	}
	dir := strings.TrimSpace(m.cfg.BackupDir)
	if dir == "" {
		dir = filepath.Join(filepath.Dir(dataAbs), "backups")
	}
	dirAbs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if rel, err := filepath.Rel(dataAbs, dirAbs); err == nil && (rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel))) {
		return "", errors.New("备份目录必须位于数据目录之外（请配置 DS_UPGRADE_BACKUP_DIR）")
	}
	if err := os.MkdirAll(dirAbs, 0700); err != nil {
		return "", err
	}
	clean := func(s string) string {
		s = StripV(s)
		var b strings.Builder
		for _, r := range s {
			if (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == '.' || r == '-' || r == '_' {
				b.WriteRune(r)
			}
		}
		if b.Len() == 0 {
			return "unknown"
		}
		return b.String()
	}
	name := fmt.Sprintf("pre-upgrade-%s-to-%s-%s.dsbak", clean(fromVer), clean(toVer), m.now().Format("20060102T150405Z"))
	return filepath.Join(dirAbs, name), nil
}

func (m *Manager) runBackup(ctx context.Context, outPath string) (BackupResult, error) {
	keyFile, passFile, ok := m.resolveBackupKey()
	if !ok {
		return BackupResult{}, ErrBackupKeyRequired
	}
	if m.cfg.BackupFunc != nil {
		return m.cfg.BackupFunc(ctx, outPath)
	}
	store := install.Store{Data: m.cfg.DataDir, KeyFile: m.cfg.KeyFile}
	dbInfo, err := store.RuntimeDBInfo()
	if err != nil {
		return BackupResult{}, errors.New("无法读取站点运行配置以执行备份")
	}
	dumpUser := dbInfo.User
	dumpPass := dbInfo.Password
	if m.hasMigrationCreds() {
		if raw, rerr := readPrivateFile(m.cfg.DBMigrationPasswordFile, 4096); rerr == nil {
			if p := strings.TrimRight(string(raw), "\r\n"); p != "" {
				dumpUser = m.cfg.DBMigrationUser
				dumpPass = p
			}
		}
	}
	manifest, err := backup.Create(ctx, backup.BackupOptions{
		DataDir:          m.cfg.DataDir,
		RootKeyFile:      m.cfg.KeyFile,
		OutPath:          outPath,
		KeyFile:          keyFile,
		PassphraseFile:   passFile,
		AllowUnencrypted: false,
		DB: backup.DBTarget{
			Address:     dbInfo.Address,
			Host:        dbInfo.Host,
			Name:        dbInfo.Name,
			Schema:      dbInfo.Schema,
			User:        dumpUser,
			Password:    dumpPass,
			RuntimeUser: dbInfo.User,
			TLS:         dbInfo.TLS,
			CA:          dbInfo.CA,
		},
		Now: m.now(),
	})
	if err != nil {
		return BackupResult{}, err
	}
	sum, _ := FileSHA256(outPath)
	return BackupResult{
		ArchivePath:   outPath,
		ArchiveSHA256: sum,
		SchemaVersion: manifest.SchemaVersion,
	}, nil
}

func (m *Manager) runMigration(ctx context.Context, binPath string) error {
	if m.cfg.MigrateFunc != nil {
		return m.cfg.MigrateFunc(ctx, binPath)
	}
	mctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(mctx, binPath, "migrate", "--data", m.cfg.DataDir, "--key-file", m.cfg.KeyFile)
	// Pass migration credential paths via env only (never CLI args, never logged).
	env := os.Environ()
	env = append(env, "DS_DB_USER="+m.cfg.DBMigrationUser, "DS_DB_PASSWORD_FILE="+m.cfg.DBMigrationPasswordFile)
	cmd.Env = env
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	return cmd.Run()
}

func (m *Manager) currentSchemaVersion(ctx context.Context) (int, error) {
	if m.cfg.SchemaVersionFn != nil {
		return m.cfg.SchemaVersionFn(ctx)
	}
	if m.cfg.DataDir == "" || m.cfg.KeyFile == "" {
		return 0, errors.New("store not configured")
	}
	return (install.Store{Data: m.cfg.DataDir, KeyFile: m.cfg.KeyFile}).SchemaVersion(ctx)
}

func (m *Manager) restartService(ctx context.Context, binPath string, isRollback bool) error {
	if m.cfg.RestartFunc != nil {
		return m.cfg.RestartFunc(ctx, binPath, isRollback)
	}
	mode := m.DetectDeployMode()
	pid := m.cfg.ServerPID
	if meta, ok := ReadServerMeta(m.cfg.DataDir); ok && processAlive(meta.PID) {
		pid = meta.PID
	}

	// Primary path (both systemd and standalone on Unix): send SIGUSR2 so the
	// running ds-panel gracefully closes listeners and execs the replaced binary
	// in-place (preserving MainPID under systemd and avoiding Restart= ambiguity).
	if pid > 0 && processAlive(pid) {
		if err := signalRestart(pid); err == nil {
			if !isRollback {
				return nil
			}
			// During rollback, give the running process a brief chance to reload;
			// if it crashed or hangs (e.g. broken new binary), fall through to terminate + spawn.
			deadline := time.Now().Add(3 * time.Second)
			for time.Now().Before(deadline) {
				if !processAlive(pid) {
					break
				}
				if hs, err := m.probeReadyz(ctx); err == nil && hs.Ready {
					return nil
				}
				time.Sleep(200 * time.Millisecond)
			}
			if processAlive(pid) {
				_ = signalTerminate(pid)
				waitExit(pid, 4*time.Second)
				if processAlive(pid) {
					_ = signalKill(pid)
					waitExit(pid, 2*time.Second)
				}
			}
		} else {
			// Platform without SIGUSR2 (e.g. Windows): stop old process then spawn.
			_ = signalTerminate(pid)
			waitExit(pid, 5*time.Second)
		}
	}

	// Process is no longer alive (crashed on exec or terminated during rollback).
	if mode == DeployModeSystemd {
		// Wait briefly in case systemd Restart= brings the service back automatically.
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if hs, err := m.probeReadyz(ctx); err == nil && hs.Ready {
				return nil
			}
			time.Sleep(300 * time.Millisecond)
		}
		if m.cfg.SystemdService != "" {
			if systemctl, err := exec.LookPath("systemctl"); err == nil {
				sctx, cancel := context.WithTimeout(ctx, 15*time.Second)
				err = exec.CommandContext(sctx, systemctl, "restart", m.cfg.SystemdService).Run()
				cancel()
				if err == nil {
					return nil
				}
			}
		}
	}

	// Standalone fallback: launch the binary directly detached. Prefer the explicit
	// non-sensitive launch arguments recorded at service startup so env-only settings
	// (data dir, key file, listen address, origin, TLS) are preserved even when the
	// helper or CLI process has a different environment.
	args, workDir := m.fallbackLaunchParams()
	cmd := exec.Command(binPath, args...)
	cmd.Env = os.Environ()
	if workDir != "" {
		if st, err := os.Stat(workDir); err == nil && st.IsDir() {
			cmd.Dir = workDir
		}
	}
	detachCmd(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	_ = cmd.Process.Release()
	return nil
}

func (m *Manager) fallbackLaunchParams() (args []string, workDir string) {
	if meta, ok := ReadServerMeta(m.cfg.DataDir); ok {
		if meta.ReadyzURL != "" {
			m.cfg.ReadyzURL = meta.ReadyzURL
		}
		if len(meta.LaunchArgs) > 0 {
			return append([]string(nil), meta.LaunchArgs...), meta.WorkDir
		}
	}
	if len(m.cfg.ServerLaunchArgs) > 0 {
		return append([]string(nil), m.cfg.ServerLaunchArgs...), m.cfg.ServerWorkDir
	}

	absOrClean := func(p string) string {
		if abs, err := filepath.Abs(p); err == nil {
			return abs
		}
		return p
	}
	dataDir := absOrClean(m.cfg.DataDir)
	keyFile := absOrClean(m.cfg.KeyFile)
	if base := m.cfg.ServerArgs; len(base) > 0 {
		args = append([]string(nil), base...)
		if args[0] != "serve" {
			args = append([]string{"serve"}, args...)
		}
		args = append(args, "--data", dataDir, "--key-file", keyFile)
		return args, m.cfg.ServerWorkDir
	}
	return []string{"serve", "--data", dataDir, "--key-file", keyFile}, m.cfg.ServerWorkDir
}

func waitExit(pid int, timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if !processAlive(pid) {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func (m *Manager) waitForHealth(ctx context.Context, oldBootID string) (HealthStatus, error) {
	timeout := m.healthTimeout()
	interval := m.healthPollInterval()
	deadline := time.Now().Add(timeout)
	var lastStatus HealthStatus
	var lastErr error

	// If we have an oldBootID from server.json and no custom HealthCheckFunc,
	// ensure we observe a new boot (or brief grace window) before trusting 200
	// so we never read a stale 200 from the pre-exec old server instance.
	needNewBoot := m.cfg.HealthCheckFunc == nil && oldBootID != ""
	bootGraceEnd := time.Now().Add(min(timeout/3, 5*time.Second))

	for {
		if ctx.Err() != nil {
			return HealthStatus{}, ctx.Err()
		}
		if needNewBoot {
			if meta, ok := ReadServerMeta(m.cfg.DataDir); ok && meta.BootID != "" && meta.BootID != oldBootID {
				needNewBoot = false
			}
		}
		if !needNewBoot || time.Now().After(bootGraceEnd) {
			hs, err := m.probeReadyz(ctx)
			lastStatus, lastErr = hs, err
			if err == nil && (hs.Ready || hs.Reason == "migration_required") {
				if !needNewBoot {
					return hs, nil
				}
				// Even after grace window, if bootId never changed and process is still old, wait until deadline.
				if meta, ok := ReadServerMeta(m.cfg.DataDir); !ok || meta.BootID != oldBootID {
					return hs, nil
				}
			}
		}
		if time.Now().After(deadline) {
			if lastErr != nil {
				return lastStatus, lastErr
			}
			return lastStatus, errors.New("readyz_timeout")
		}
		select {
		case <-ctx.Done():
			return HealthStatus{}, ctx.Err()
		case <-time.After(interval):
		}
	}
}

func (m *Manager) probeReadyz(ctx context.Context) (HealthStatus, error) {
	if m.cfg.HealthCheckFunc != nil {
		return m.cfg.HealthCheckFunc(ctx)
	}
	u := strings.TrimSpace(m.cfg.ReadyzURL)
	if u == "" {
		return HealthStatus{}, errors.New("readyz URL not configured")
	}
	pctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(pctx, http.MethodGet, u, nil)
	if err != nil {
		return HealthStatus{}, err
	}
	tr := &http.Transport{Proxy: nil, DisableKeepAlives: true}
	defer tr.CloseIdleConnections()
	client := &http.Client{
		Timeout:   3 * time.Second,
		Transport: tr,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return HealthStatus{}, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	var parsed struct {
		Ready  bool   `json:"ready"`
		Reason string `json:"reason"`
	}
	_ = json.Unmarshal(body, &parsed)
	if resp.StatusCode == http.StatusOK && parsed.Ready {
		return HealthStatus{Ready: true}, nil
	}
	return HealthStatus{Ready: false, Reason: parsed.Reason}, nil
}

func (m *Manager) writeAudit(ctx context.Context, action, target, outcome string, meta map[string]any) {
	if m.cfg.AuditFunc != nil {
		m.cfg.AuditFunc(ctx, action, target, outcome, meta)
		return
	}
	if m.cfg.DataDir == "" || m.cfg.KeyFile == "" {
		return
	}
	store := install.Store{Data: m.cfg.DataDir, KeyFile: m.cfg.KeyFile}
	dep := &install.Deployment{Store: store}
	// Open directly via sealed runtime config so audit works even during helper process.
	dbInfo, err := store.RuntimeDBInfo()
	if err != nil {
		_ = dep
		return
	}
	// Best-effort audit recording using runtime credentials; never fail upgrade if DB is in maintenance mode.
	_ = writeAuditDirect(ctx, dbInfo, action, target, outcome, meta)
}

func copyFileMode(src, dst string, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		_ = os.Remove(dst)
		return err
	}
	if err := out.Chmod(mode); err != nil {
		out.Close()
		_ = os.Remove(dst)
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		_ = os.Remove(dst)
		return err
	}
	return out.Close()
}
