//go:build !linux || android

package ble

// 只有 Linux（BlueZ）提供 ble。macOS 与 iOS 不给真实地址（§6.6），Windows 与 Android 上没有实现。
func platformBackend() Backend { return nil }
