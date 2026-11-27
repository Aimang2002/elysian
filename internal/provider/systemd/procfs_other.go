//go:build !linux

package systemd

import "errors"

func readSelfCgroup() (string, error) { return "", errors.New("cgroups need Linux") }

type cgroupUsage struct {
	cpuUsec   uint64
	memory    uint64
	processes int
}

func readCgroup(string, string) (cgroupUsage, error) {
	return cgroupUsage{}, errors.New("cgroups need Linux")
}
