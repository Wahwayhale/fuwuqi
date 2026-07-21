package database

type User struct {
	ID           string
	Username     string
	PasswordHash string
	Role         string
	CreatedAt    string
	UpdatedAt    string
}

type Service struct {
	ID                          string
	Name                        string
	ProjectType                 string
	RuntimeVersion              string
	Status                      string
	ContainerID                 string
	ImageID                     string
	Port                        int
	MemoryLimitMB               int
	DiskLimitGB                 int
	CPULimit                    float64
	ProjectSource               string
	ProjectPath                 string
	GitURL                      string
	GitBranch                   string
	AutoRestart                 bool
	RestartCount                int
	HealthCheckType             string
	HealthCheckPath             string
	HealthCheckExpectedStatus   int
	HealthCheckTimeoutSeconds   int
	HealthCheckIntervalSeconds  int
	HealthCheckFailureThreshold int
	DiskUsedMB                  float64
	DiskQuotaStatus             string
	DiskCheckedAt               *string
	CreatedAt                   string
	UpdatedAt                   string
}

type EnvironmentVariable struct {
	ID        string
	ServiceID string
	Key       string
	Value     string
	IsSecret  bool
}

type Endpoint struct {
	ID           string
	ServiceID    string
	Domain       string
	DomainType   string
	TunnelType   string
	SSLStatus    string
	SSLExpiresAt *string
	CreatedAt    string
}

type DatabaseInstance struct {
	ID              string
	Name            string
	DBType          string
	DBVersion       string
	ContainerID     string
	InternalHost    string
	InternalPort    int
	DiskLimitGB     int
	VolumePath      string
	PasswordHash    string
	BackupEnabled   bool
	BackupCron      string
	BackupRetention int
	DiskUsedMB      float64
	DiskQuotaStatus string
	DiskCheckedAt   *string
	Status          string
	CreatedAt       string
	UpdatedAt       string
}

type Backup struct {
	ID                 string
	DatabaseID         string
	FilePath           string
	FileSizeMB         float64
	Status             string
	ChecksumSHA256     string
	VerificationStatus string
	VerifiedAt         *string
	VerificationError  string
	DrillStatus        string
	DrillCheckedAt     *string
	DrillError         string
	CreatedAt          string
}

type Alert struct {
	ID          string
	ServiceID   string
	Level       string
	Message     string
	Fingerprint string
	Resolved    bool
	CreatedAt   string
}
