package assets

import _ "embed"

//go:embed tray-ok.png
var TrayOKPNG []byte

//go:embed tray-pending.png
var TrayPendingPNG []byte

//go:embed tray-locked.png
var TrayLockedPNG []byte
