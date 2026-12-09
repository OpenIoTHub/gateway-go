package ble

import "context"

// Backend 是一个蓝牙控制器。同一个 Backend 同时服务所有的 ble 流，方法可以并发调用。
// 返回的错误用 *Error 表示协议里的错误代码；其他错误按 failed 应答（超时按 timeout）。
type Backend interface {
	// Ready 报告控制器此刻能不能用；不能用时返回给人看的原因。
	Ready() error
	// Connections 是同时能保持的 GATT 连接数（所有流合计），0 表示只能扫描。
	Connections() int
	// Active 报告是否支持主动扫描。
	Active() bool
	// Raw 报告 adv 的 Data 是不是空中收到的原始字节（能力参数 raw）；false 表示是按解析后的字段重新编的。
	Raw() bool
	// StartScan 让 sc 开始收到广播；同一个 sc 再次调用时只更新扫描方式。
	StartScan(sc Scanner, active bool) error
	// StopScan 停止交给 sc 广播；sc 没有在扫描时什么都不做。
	StopScan(sc Scanner)
	// Connect 建立一条 GATT 连接。addressType 为 "" 时由后端决定（最近一次广播里的类型或协议栈的判断）。
	// ctx 到期时放弃并返回 ctx 的错误。连接建立之后，这条连接上的通知与断开交给 events。
	// 别的流连着同一地址时可以共用底层连接。
	Connect(ctx context.Context, address, addressType string, events LinkEvents) (Link, error)
}

// Scanner 接收广播。Advertisement 不能阻塞：它和别的流共用一个分发协程。
type Scanner interface {
	Advertisement(adv *Advertisement)
}

// LinkEvents 接收一条连接上的事件。方法不能阻塞。
type LinkEvents interface {
	// Notification 是对端发来的通知或指示；handle 是特征值的句柄。
	Notification(handle uint16, value []byte)
	// Disconnected 在连接被对端或控制器断开时调用一次，reason 是 HCI 断开原因（不知道时为 0）。
	// 访问端自己 Close 的连接不再调用它。
	Disconnected(reason int)
}

// Link 是一条 GATT 连接。方法会被同一条连接的指令依次调用（不并发），Close 例外。
type Link interface {
	// MTU 是协商好的 ATT MTU。
	MTU() int
	Services(ctx context.Context) ([]Service, error)
	// Read / Write 的 handle 可以是特征值，也可以是描述符。
	Read(ctx context.Context, handle uint16) ([]byte, error)
	Write(ctx context.Context, handle uint16, value []byte, withResponse bool) error
	// Subscribe 打开或关闭一个特征值的通知（indicate 为 true 时要指示），由实现去写 CCCD。
	Subscribe(ctx context.Context, handle uint16, enable, indicate bool) error
	// Close 断开这条连接，可以重复调用。之后不再有事件。
	Close()
}

// Advertisement 是收到的一次广播。
type Advertisement struct {
	// Address 是大写、冒号分隔的地址，AddressType 是 public 或 random（不知道时为 ""，事件里省略）。
	Address     string
	AddressType string
	RSSI        int
	// Data 是广播数据的原始字节，ScanResponse 是扫描应答的原始字节（没有时为 nil）。
	Data         []byte
	ScanResponse []byte
	Connectable  bool
}

// Service 是 services 应答里的一个服务（字段名是线协议的一部分）。
type Service struct {
	UUID            string           `json:"uuid"`
	Start           uint16           `json:"start"`
	End             uint16           `json:"end"`
	Characteristics []Characteristic `json:"characteristics"`
}

// Characteristic 是一个特征；Handle 是特征值的句柄。
type Characteristic struct {
	UUID        string       `json:"uuid"`
	Handle      uint16       `json:"handle"`
	Properties  []string     `json:"properties"`
	Descriptors []Descriptor `json:"descriptors"`
}

// Descriptor 是一个描述符。
type Descriptor struct {
	UUID   string `json:"uuid"`
	Handle uint16 `json:"handle"`
}
