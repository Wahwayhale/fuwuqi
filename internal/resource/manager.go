package resource

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/homeserv/homeserv/internal/wsl"
)

type Manager struct {
	wsl *wsl.Manager
}

func NewManager(w *wsl.Manager) *Manager {
	return &Manager{wsl: w}
}

type HostResources struct {
	CPUPercent    float64 `json:"cpu_percent"`
	MemoryTotalMB int64   `json:"memory_total_mb"`
	MemoryUsedMB  int64   `json:"memory_used_mb"`
	MemoryPercent float64 `json:"memory_percent"`
	DiskTotalGB   float64 `json:"disk_total_gb"`
	DiskUsedGB    float64 `json:"disk_used_gb"`
	DiskPercent   float64 `json:"disk_percent"`
}

type ContainerResources struct {
	ContainerID string  `json:"container_id"`
	CPUPercent  float64 `json:"cpu_percent"`
	MemoryMB    float64 `json:"memory_mb"`
}

func (m *Manager) GetHostResources() (*HostResources, error) {
	cpuOut, err := m.wsl.Run("top -bn1 | grep 'Cpu(s)' | awk '{print $2}'")
	if err != nil {
		cpuOut = "0"
	}
	cpu, _ := strconv.ParseFloat(strings.TrimSpace(cpuOut), 64)

	memOut, err := m.wsl.Run("free -m | grep Mem")
	if err != nil {
		memOut = "0 0 0"
	}
	memFields := strings.Fields(strings.TrimSpace(memOut))
	var memTotal, memUsed int64
	if len(memFields) >= 3 {
		memTotal, _ = strconv.ParseInt(memFields[1], 10, 64)
		memUsed, _ = strconv.ParseInt(memFields[2], 10, 64)
	}

	diskOut, err := m.wsl.Run("df -BG / | tail -1 | awk '{print $2,$3,$5}'")
	if err != nil {
		diskOut = "0 0 0%"
	}
	diskFields := strings.Fields(strings.TrimSpace(diskOut))
	var diskTotal, diskUsed float64
	var diskPercent float64
	if len(diskFields) >= 3 {
		diskTotal, _ = strconv.ParseFloat(strings.TrimSuffix(diskFields[0], "G"), 64)
		diskUsed, _ = strconv.ParseFloat(strings.TrimSuffix(diskFields[1], "G"), 64)
		diskPercent, _ = strconv.ParseFloat(strings.TrimSuffix(diskFields[2], "%"), 64)
	}

	memPercent := float64(0)
	if memTotal > 0 {
		memPercent = float64(memUsed) / float64(memTotal) * 100
	}

	return &HostResources{
		CPUPercent:    cpu,
		MemoryTotalMB: memTotal,
		MemoryUsedMB:  memUsed,
		MemoryPercent: memPercent,
		DiskTotalGB:   diskTotal,
		DiskUsedGB:    diskUsed,
		DiskPercent:   diskPercent,
	}, nil
}

func (m *Manager) GetContainerResources(containerID string) (*ContainerResources, error) {
	out, err := m.wsl.Run(fmt.Sprintf("nerdctl stats --no-stream --format '{{.CPUPerc}} {{.MemUsage}}' %s", containerID))
	if err != nil {
		return &ContainerResources{ContainerID: containerID}, nil
	}

	fields := strings.Fields(strings.TrimSpace(out))
	result := &ContainerResources{ContainerID: containerID}

	if len(fields) >= 1 {
		result.CPUPercent, _ = strconv.ParseFloat(strings.TrimSuffix(fields[0], "%"), 64)
	}
	if len(fields) >= 2 {
		memParts := strings.Split(fields[1], "/")
		if len(memParts) >= 1 {
			memStr := strings.TrimSpace(memParts[0])
			if strings.HasSuffix(memStr, "MiB") {
				result.MemoryMB, _ = strconv.ParseFloat(strings.TrimSuffix(memStr, "MiB"), 64)
			} else if strings.HasSuffix(memStr, "GiB") {
				v, _ := strconv.ParseFloat(strings.TrimSuffix(memStr, "GiB"), 64)
				result.MemoryMB = v * 1024
			}
		}
	}

	return result, nil
}