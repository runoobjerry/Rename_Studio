//go:build !windows && !darwin && !linux

package local

func listDirFromFD(dirFD int) ([]entryStat, error) {
	return listDirViaReadDir(dirFD)
}
