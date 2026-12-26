package storage

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
)

const (
	DefaultBackupAt        = "03:00"
	BackupEveryDaily       = "daily"
	BackupEveryWeekly      = "weekly"
	MinBackupRetention     = 3
	MaxBackupRetention     = 30
	DefaultBackupRetention = 7
)

type Config struct {
	Path               string             `json:"path"`
	BusyTimeout        configkit.Duration `json:"busy_timeout"`
	MaxOpenConnections int                `json:"max_open_connections"`
	ArtifactQuota      configkit.ByteSize `json:"artifact_quota"`
	BackupDirectory    string             `json:"backup_directory"`
	BackupAt           string             `json:"backup_at"`
	BackupEvery        string             `json:"backup_every"`
	BackupRetention    int                `json:"backup_retention"`
}

func Default() Config {
	return Config{
		BusyTimeout:        configkit.Duration(5 * time.Second),
		MaxOpenConnections: 4,
		ArtifactQuota:      configkit.ByteSize(5 << 30),
		BackupAt:           DefaultBackupAt,
		BackupEvery:        BackupEveryDaily,
		BackupRetention:    DefaultBackupRetention,
	}
}

func ParseBackupAt(raw string) (hour, minute int, err error) {
	trimmed := strings.TrimSpace(raw)
	parts := strings.Split(trimmed, ":")
	if len(parts) != 2 || len(parts[0]) != 2 || len(parts[1]) != 2 {
		return 0, 0, errors.New("must be in HH:MM 24-hour format")
	}
	h, err := strconv.Atoi(parts[0])
	if err != nil || h < 0 || h > 23 {
		return 0, 0, errors.New("hour must be between 00 and 23")
	}
	m, err := strconv.Atoi(parts[1])
	if err != nil || m < 0 || m > 59 {
		return 0, 0, errors.New("minute must be between 00 and 59")
	}
	return h, m, nil
}

func (c *Config) Validate() error {
	if c == nil {
		return configkit.Invalid("", "must not be nil")
	}
	if c.MaxOpenConnections < 1 || c.MaxOpenConnections > 16 {
		return configkit.Invalid("max_open_connections", fmt.Sprintf("%d is out of range (1-16)", c.MaxOpenConnections))
	}
	if c.BusyTimeout <= 0 {
		return configkit.Invalid("busy_timeout", "must be positive")
	}
	if c.ArtifactQuota <= 0 {
		return configkit.Invalid("artifact_quota", "must be positive")
	}
	if _, _, err := ParseBackupAt(c.BackupAt); err != nil {
		return configkit.Invalid("backup_at", err.Error())
	}
	switch strings.TrimSpace(c.BackupEvery) {
	case BackupEveryDaily, BackupEveryWeekly:
	default:
		return configkit.Invalid("backup_every", "must be daily or weekly")
	}
	if c.BackupRetention < MinBackupRetention || c.BackupRetention > MaxBackupRetention {
		return configkit.Invalid("backup_retention", fmt.Sprintf("must be between %d and %d", MinBackupRetention, MaxBackupRetention))
	}
	return nil
}
