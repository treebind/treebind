/*
Copyright The Treebind Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package place

import (
	"errors"
	"io/fs"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

// changedAt is when the file last changed in any way, its content, its mode or its name.
func changedAt(info fs.FileInfo) int64 {
	if stat, ok := info.Sys().(*syscall.Stat_t); ok {
		return stat.Ctim.Nano()
	}
	return 0
}

// renameNew renames a file when nothing has the new name, in one step. A volume that cannot do it is errors.ErrUnsupported: NFS for one.
func renameNew(in *os.File, from, to string) error {
	err := unix.Renameat2(int(in.Fd()), from, int(in.Fd()), to, unix.RENAME_NOREPLACE)
	if errors.Is(err, unix.EINVAL) {
		return errors.ErrUnsupported
	}
	return err
}

// syncVolume brings all that was written to the volume of the directory to the disk.
func syncVolume(in *os.File) error { return unix.Syncfs(int(in.Fd())) }
