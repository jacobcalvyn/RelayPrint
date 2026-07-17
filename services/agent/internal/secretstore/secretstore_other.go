//go:build !darwin && !windows

package secretstore

func platformMasterKey(dataDir string) ([]byte, error) {
	return fileMasterKey(dataDir)
}
