//go:build !windows

package transfer

import "os"

func folderLink(info os.FileInfo) bool { return info.Mode()&os.ModeSymlink != 0 }
