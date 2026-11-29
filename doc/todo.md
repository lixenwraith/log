# To Do

- `min_disk_free_kb` is inert without statfs. Windows has `GetDiskFreeSpaceExW` through `syscall.NewLazyDLL`, OpenBSD `syscall.Statfs` with `F_bavail` and `F_bsize`; NetBSD, Solaris and illumos need `statvfs`, which `syscall` lacks.
