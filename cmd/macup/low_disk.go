package main

import (
	"fmt"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/state"
)

var freeDiskKiBFn = state.FreeDiskKiB

// lowDisk reports free space in GB when it is under min_free_disk_gb. Background
// runs skip on it; interactive runs only warn.
func lowDisk(cfg *config.Config) (freeGB float64, low bool) {
	free := freeDiskKiBFn()
	return float64(free) / (1024 * 1024), free < int64(cfg.Schedule.MinFreeDiskGB)*1024*1024
}

func lowDiskLine(cfg *config.Config) string {
	free, low := lowDisk(cfg)
	if !low {
		return ""
	}
	return fmt.Sprintf("low disk space (%.1f GB free, under %d GB); updates may fail", free, cfg.Schedule.MinFreeDiskGB)
}

// lowDiskBadge is the short form for the live screen's header.
func lowDiskBadge(cfg *config.Config) string {
	free, low := lowDisk(cfg)
	if !low {
		return ""
	}
	return fmt.Sprintf("LOW DISK: %.1f GB FREE", free)
}
