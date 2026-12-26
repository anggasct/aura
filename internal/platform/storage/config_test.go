package storage

import "testing"

func TestStorageConfigValidate(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Config)
		want   string
	}{
		{name: "default", mutate: func(*Config) {}},
		{name: "connections min accepted", mutate: func(c *Config) { c.MaxOpenConnections = 1 }},
		{name: "connections max accepted", mutate: func(c *Config) { c.MaxOpenConnections = 16 }},
		{name: "backup retention min accepted", mutate: func(c *Config) { c.BackupRetention = 3 }},
		{name: "backup retention max accepted", mutate: func(c *Config) { c.BackupRetention = 30 }},
		{name: "backup every weekly accepted", mutate: func(c *Config) { c.BackupEvery = BackupEveryWeekly }},
		{
			name:   "connections too low",
			mutate: func(c *Config) { c.MaxOpenConnections = 0 },
			want:   "max_open_connections: config_invalid: 0 is out of range (1-16)",
		},
		{
			name:   "connections too high",
			mutate: func(c *Config) { c.MaxOpenConnections = 17 },
			want:   "max_open_connections: config_invalid: 17 is out of range (1-16)",
		},
		{
			name:   "busy timeout zero",
			mutate: func(c *Config) { c.BusyTimeout = 0 },
			want:   "busy_timeout: config_invalid: must be positive",
		},
		{
			name:   "artifact quota zero",
			mutate: func(c *Config) { c.ArtifactQuota = 0 },
			want:   "artifact_quota: config_invalid: must be positive",
		},
		{
			name:   "backup at invalid",
			mutate: func(c *Config) { c.BackupAt = "25:00" },
			want:   "backup_at: config_invalid: hour must be between 00 and 23",
		},
		{
			name:   "backup every invalid",
			mutate: func(c *Config) { c.BackupEvery = "hourly" },
			want:   "backup_every: config_invalid: must be daily or weekly",
		},
		{
			name:   "backup retention too low",
			mutate: func(c *Config) { c.BackupRetention = 2 },
			want:   "backup_retention: config_invalid: must be between 3 and 30",
		},
		{
			name:   "backup retention too high",
			mutate: func(c *Config) { c.BackupRetention = 31 },
			want:   "backup_retention: config_invalid: must be between 3 and 30",
		},
		{
			name: "two broken fields report first failure only",
			mutate: func(c *Config) {
				c.MaxOpenConnections = 0
				c.BusyTimeout = 0
			},
			want: "max_open_connections: config_invalid: 0 is out of range (1-16)",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Default()
			tc.mutate(&cfg)
			err := cfg.Validate()
			if tc.want == "" {
				if err != nil {
					t.Fatalf("Validate() = %v, want nil", err)
				}
				return
			}
			if err == nil || err.Error() != tc.want {
				t.Fatalf("Validate() = %v, want %q", err, tc.want)
			}
		})
	}
}
