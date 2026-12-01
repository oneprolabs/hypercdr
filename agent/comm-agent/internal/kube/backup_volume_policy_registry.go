package kube

type backupVolumeAdapter func(parameters map[string]string) bool

var backupVolumeAdapters = map[string]backupVolumeAdapter{
	"driver.longhorn.io": adaptLonghornBackupVolume,
}
