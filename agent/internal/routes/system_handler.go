package routes

import (
	"context"
	"net/http"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/agent/internal/utils"
	"github.com/hhftechnology/traefik-log-dashboard/agent/pkg/logs"
	"github.com/hhftechnology/traefik-log-dashboard/agent/pkg/system"
)

// HandleSystemLogs handles requests for system logs listing
func (h *Handler) HandleSystemLogs(w http.ResponseWriter, r *http.Request) {
	logSizes, err := logs.GetLogSizes(h.config.AccessPath)
	if err != nil {
		utils.RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	utils.RespondJSON(w, http.StatusOK, logSizes)
}

// HandleSystemResources serves v3's resources route. With monitoring off it
// answers 200 with status disabled, never 403 (#183). Its disk block is the
// first configured disk path, not "/" (#99).
func (h *Handler) HandleSystemResources(w http.ResponseWriter, r *http.Request) {
	if !h.config.SystemMonitoring {
		utils.RespondJSON(w, http.StatusOK, map[string]interface{}{
			"status":              "disabled",
			"system_monitoring":   false,
			"message":             "System monitoring is disabled",
			"resources_available": false,
		})
		return
	}

	diskPath := ""
	if paths := h.config.ReportDiskPaths(); len(paths) > 0 {
		diskPath = paths[0]
	}
	stats, err := system.MeasureSystem(diskPath)
	if err != nil {
		utils.RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	utils.RespondJSON(w, http.StatusOK, stats)
}

// systemV1 is the contract's AgentSystem less agentId, which the dashboard
// fills, plus each disk's mount point.
type systemV1 struct {
	Monitoring  string   `json:"monitoring"`
	CollectedAt *string  `json:"collectedAt"`
	CPU         cpuV1    `json:"cpu"`
	Memory      memoryV1 `json:"memory"`
	Disks       []diskV1 `json:"disks"`
}

type cpuV1 struct {
	UsagePercent *float64 `json:"usagePercent"`
	Cores        *int     `json:"cores"`
}

type memoryV1 struct {
	TotalBytes *uint64 `json:"totalBytes"`
	UsedBytes  *uint64 `json:"usedBytes"`
}

type diskV1 struct {
	Path       string  `json:"path"`
	MountPoint *string `json:"mountPoint"`
	TotalBytes *uint64 `json:"totalBytes"`
	UsedBytes  *uint64 `json:"usedBytes"`
}

// systemMeasureTimeout bounds one measurement.
const systemMeasureTimeout = 5 * time.Second

// HandleV1System serves GET /api/v1/system: CPU, memory and the configured
// disk paths (#99). With monitoring off it answers 200 with monitoring
// disabled, every value null and no disks (#183).
func (h *Handler) HandleV1System(w http.ResponseWriter, r *http.Request) {
	if len(r.URL.Query()) > 0 {
		writeV1Error(w, http.StatusBadRequest, "validation_failed", "This operation takes no parameters.", newRequestID())
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	out := systemV1{Monitoring: "disabled", Disks: []diskV1{}}
	if !h.config.SystemMonitoring {
		utils.RespondJSON(w, http.StatusOK, out)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), systemMeasureTimeout)
	defer cancel()
	rep := system.Measure(ctx, h.config.ReportDiskPaths())
	at := rep.CollectedAt.Format(contractTime)
	out.Monitoring, out.CollectedAt = "enabled", &at
	out.CPU = cpuV1{UsagePercent: rep.CPUPercent, Cores: rep.Cores}
	out.Memory = memoryV1{TotalBytes: rep.MemTotal, UsedBytes: rep.MemUsed}
	for _, d := range rep.Disks {
		dv := diskV1{Path: d.Path, TotalBytes: d.Total, UsedBytes: d.Used}
		if d.MountPoint != "" {
			mp := d.MountPoint
			dv.MountPoint = &mp
		}
		out.Disks = append(out.Disks, dv)
	}
	utils.RespondJSON(w, http.StatusOK, out)
}
