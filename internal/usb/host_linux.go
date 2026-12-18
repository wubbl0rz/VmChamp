package usb

// Host lists this host's USB devices (Scan of SysRoot).
func Host() ([]Device, error) { return Scan(SysRoot) }

// noAccessWhy is Match.Why for a device this user may not open.
const noAccessWhy = "your user has no access to it on this host: vmchamp setup asks to add the USB access rule"
