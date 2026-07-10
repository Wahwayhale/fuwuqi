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
	ID             string
	Name           string
	ProjectType    string
	RuntimeVersion string
	Status         string
	ContainerID    string
	ImageID        string
	Port           int
	MemoryLimitMB  int
	DiskLimitGB    int
	CPULimit       float64
	ProjectSource  string
	ProjectPath    string
	GitURL         string
	GitBranch      string
	AutoRestart    bool
	RestartCount   int
	CreatedAt      string
	UpdatedAt      string
}

type EnvironmentVariable struct {
	ID        string
	ServiceID string
	Key       string
	Value     string
	IsSecret  bool
}

type Endpoint struct {
	ID            string
	ServiceID     string
	Domain        string
	DomainType    string
	TunnelType    string
	SSLStatus     string
	SSLExpiresAt  *string
}

type DatabaseInstance struct {
	ID               string
	Name             string
	DBType           string
	DBVersion        string
	ContainerID      string
	InternalHost     string
	InternalPort     int
	DiskLimitGB      int
	VolumePath       string
	PasswordHash     string
	BackupEnabled    bool
	BackupCron       string
	BackupRetention  int
	Status           string
	CreatedAt        string
	UpdatedAt        string
}

type Backup struct {
	ID          string
	DatabaseID  string
	FilePath    string
	FileSizeMB  float64
	Status      string
	CreatedAt   string
}

type Alert struct {
	ID        string
	ServiceID string
	Level     string
	Message   string
	Resolved  bool
	CreatedAt string
}

type RuntimeState struct {
	ID               string
	WSL2Installed    bool
	ContainerdReady  bool
	TraefikReady     bool
	RuntimeVersion   string
	LastCheck        *string
}