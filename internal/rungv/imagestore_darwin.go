package rungv

import (
	"log"

	"golang.org/x/sys/unix"
)

// backupExcluded is the property list, the string com.apple.backupd, that
// tmutil addexclusion leaves in the attribute excludeAttr of a folder.
// tmutil itself can take many seconds.
const (
	excludeAttr    = "com.apple.metadata:com_apple_backup_excludeItem"
	backupExcluded = "bplist00_\x10\x11com.apple.backupd\x08" +
		"\x00\x00\x00\x00\x00\x00\x01\x01\x00\x00\x00\x00\x00\x00\x00\x01" +
		"\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x1c"
)

// excludeFromBackup keeps Time Machine from copying dir, as it does not copy
// ~/Library/Caches: images are large, and most can be downloaded again.
func excludeFromBackup(dir string) {
	if _, err := unix.Getxattr(dir, excludeAttr, nil); err == nil {
		return
	}
	if err := unix.Setxattr(dir, excludeAttr, []byte(backupExcluded), 0); err != nil {
		log.Printf("rungvx: keep %s out of backups: %v", dir, err)
	}
}
