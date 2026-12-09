//go:build linux && !android

package ble

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
	"golang.org/x/sys/unix"
)

// Linux 上的控制器是 BlueZ，经系统 D-Bus 使用：扫描用 Adapter1.StartDiscovery，
// GATT 用 Device1 与 GattService1 / GattCharacteristic1 / GattDescriptor1 对象。
// 原始广播字节从内核的 mgmt 套接字取（mgmt_linux.go，要 CAP_NET_ADMIN）；
// 拿不到时用 BlueZ 解析过的 Device1 属性拼回 AD 结构（advFields）。
const (
	bluezName     = "org.bluez"
	ifaceAdapter  = "org.bluez.Adapter1"
	ifaceDevice   = "org.bluez.Device1"
	ifaceGattSvc  = "org.bluez.GattService1"
	ifaceGattChar = "org.bluez.GattCharacteristic1"
	ifaceGattDesc = "org.bluez.GattDescriptor1"
	ifaceProps    = "org.freedesktop.DBus.Properties"
	ifaceObjMgr   = "org.freedesktop.DBus.ObjectManager"

	// defaultConnections：BlueZ 报告不了控制器能同时保持几条 LE 连接，按约定报 3。
	defaultConnections = 3
	// probeInterval：连不上 D-Bus 或找不到控制器时，隔这么久才再试一次（GetGatewayInfo 不会被拖慢）。
	probeInterval = 10 * time.Second
	probeTimeout  = 3 * time.Second
	// callTimeout 是扫描开关、断开这类不属于某条指令的调用的超时。
	callTimeout = 5 * time.Second
	// defaultMTU：BlueZ 太老、没有 MTU 属性时报 ATT 的最小 MTU。
	defaultMTU = 23
	// servicesPoll：连接之后隔这么久看一次服务发现完成没有。
	servicesPoll = 100 * time.Millisecond
	// deviceCacheLimit 是为拼广播缓存的设备属性条数上限。
	deviceCacheLimit = 4096
	// notifyBuffer 比任何属性值都大（ATT 属性值最长 512 字节）。
	notifyBuffer = 4096
)

var bluezBackend = newBlueZ()

func platformBackend() Backend { return bluezBackend }

type bluez struct {
	// probeMu 保证同一时刻只有一次探测；scanMu 让扫描的开关按顺序执行。两者都不在 mu 里面拿。
	probeMu sync.Mutex
	scanMu  sync.Mutex
	dedup   *dedup

	mu       sync.Mutex
	conn     *dbus.Conn
	probedAt time.Time
	probeErr error
	adapter  dbus.ObjectPath
	powered  bool
	// scanners 是正在扫描的流；discovering 表示我们的 StartDiscovery 在生效
	scanners    map[Scanner]bool
	discovering bool
	// raw 是 mgmt 套接字；nil 时广播从 cache 里的 Device1 属性拼出来
	raw      *mgmtSocket
	rawTried bool
	cache    map[dbus.ObjectPath]map[string]dbus.Variant
	fetching map[dbus.ObjectPath]bool
	// seen 记着每个地址最近一次广播的地址类型与数据：connect 省略 addressType 时用前者，
	// 单独到来的扫描应答配上后者（§6.6）
	seen map[string]seenAdv
	// devices 是本网关建立的 GATT 连接（所有流合计），键是设备的对象路径
	devices map[dbus.ObjectPath]*device
	// reasons 是 Device1.Disconnected 信号带来的断开原因，等 Connected 变成 false 时取走
	reasons map[dbus.ObjectPath]int
	// notifying 是用 StartNotify 打开的订阅（通知经 Value 属性的变化到达），键是特征的对象路径
	notifying map[dbus.ObjectPath]*subscription
}

func newBlueZ() *bluez {
	return &bluez{
		dedup:     newDedup(),
		scanners:  map[Scanner]bool{},
		cache:     map[dbus.ObjectPath]map[string]dbus.Variant{},
		fetching:  map[dbus.ObjectPath]bool{},
		seen:      map[string]seenAdv{},
		devices:   map[dbus.ObjectPath]*device{},
		reasons:   map[dbus.ObjectPath]int{},
		notifying: map[dbus.ObjectPath]*subscription{},
	}
}

type seenAdv struct {
	addressType string
	data        []byte
}

// seenLimit 是 seen 记录的地址数上限，满了清空重来。
const seenLimit = 4096

// device 是一条到某个设备的 GATT 连接，几条流同时连同一设备时共用。
type device struct {
	path    dbus.ObjectPath
	address string
	// ready 在连接过程结束时关闭，结果在 err
	ready chan struct{}
	err   error
	// external：我们连接之前它就已经连着（别的程序连的），最后一个用户走时不去断开它
	external bool
	// dropped：连接过程中就收到了断开（由 bluez.mu 保护）
	dropped bool
	mtu     int
	// closing：最后一个用户走了，正在断开；gone 在它从 devices 里拿掉时关闭
	closing  bool
	gone     chan struct{}
	goneOnce sync.Once
	// subMu 让这个设备上的订阅与退订按顺序执行（其中有 D-Bus 调用，不在 bluez.mu 里）
	subMu sync.Mutex
	// 以下由 bluez.mu 保护
	users map[*link]bool
	attrs *attrTable
	subs  map[dbus.ObjectPath]*subscription
}

func (d *device) markGone() { d.goneOnce.Do(func() { close(d.gone) }) }

// link 是一条流上的一个 conn（实现 Link）。
type link struct {
	b      *bluez
	dev    *device
	events LinkEvents
	mtu    int
	// 以下由 bluez.mu 保护
	closed bool
	subs   map[dbus.ObjectPath]bool
}

// subscription 是一个特征值上打开的通知，订阅了它的 link 共用。
type subscription struct {
	char   dbus.ObjectPath
	handle uint16
	// file 是 AcquireNotify 给的套接字，nil 表示用的是 StartNotify
	file  *os.File
	users map[*link]bool
}

// attr 是一个可以按句柄读写的属性：特征值或描述符。
type attr struct {
	path  dbus.ObjectPath
	iface string
	uuid  string
	flags []string
	// cccd：特征有客户端特征配置描述符（没有就订阅不了）
	cccd bool
}

type attrTable struct {
	services []Service
	byHandle map[uint16]attr
	mtu      int
}

// Ready 实现 Backend。
func (b *bluez) Ready() error {
	_, _, err := b.state()
	return err
}

// Connections 实现 Backend。
func (b *bluez) Connections() int { return defaultConnections }

// Active 实现 Backend：BlueZ 的 StartDiscovery 就是主动扫描。
func (b *bluez) Active() bool { return true }

// Raw 实现 Backend：mgmt 套接字能用时 data 是原始字节，退回 Device1 属性时不是。
func (b *bluez) Raw() bool {
	if _, _, err := b.state(); err != nil {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.raw != nil
}

// state 返回 D-Bus 连接与当前控制器，必要时（重新）连接 D-Bus、查找控制器。
// 连接活着的时候，控制器的增减与开关由信号更新，不用每次查询。
func (b *bluez) state() (*dbus.Conn, dbus.ObjectPath, error) {
	if conn, adapter, err, ok := b.cachedState(); ok {
		return conn, adapter, err
	}
	b.probeMu.Lock()
	defer b.probeMu.Unlock()
	if conn, adapter, err, ok := b.cachedState(); ok {
		return conn, adapter, err
	}
	b.probe()
	conn, adapter, err, _ := b.cachedState()
	return conn, adapter, err
}

// cachedState 返回已知的状态；ok 为 false 表示需要重新探测。
func (b *bluez) cachedState() (*dbus.Conn, dbus.ObjectPath, error, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	alive := b.conn != nil && b.conn.Connected()
	switch {
	case alive && b.adapter != "" && b.powered:
		return b.conn, b.adapter, nil, true
	case alive && b.adapter != "":
		return b.conn, b.adapter, errors.New("the Bluetooth controller is powered off"), true
	case !b.probedAt.IsZero() && time.Since(b.probedAt) < probeInterval:
		err := b.probeErr
		if err == nil {
			err = errors.New("no Bluetooth controller")
		}
		return nil, "", err, true
	}
	return nil, "", nil, false
}

// probe 连接系统 D-Bus（如果还没有），再从 BlueZ 的对象里挑一个控制器。
func (b *bluez) probe() {
	b.mu.Lock()
	conn := b.conn
	b.mu.Unlock()
	if conn == nil || !conn.Connected() {
		if conn != nil {
			// 旧连接的信号协程可能还没来得及收尾：先在这里把它上面的一切作废
			b.busLost(conn)
		}
		c, err := connectSystemBus()
		if err != nil {
			b.setProbe(nil, "", false, fmt.Errorf("cannot connect to the D-Bus system bus: %w", err))
			return
		}
		if err := b.watch(c); err != nil {
			c.Close()
			b.setProbe(nil, "", false, fmt.Errorf("cannot subscribe to BlueZ signals: %w", err))
			return
		}
		conn = c
	}
	ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
	defer cancel()
	objs, err := managedObjects(ctx, conn)
	if err != nil {
		b.setProbe(conn, "", false, fmt.Errorf("cannot reach BlueZ: %w", err))
		return
	}
	adapter, powered := pickAdapter(objs)
	var perr error
	if adapter == "" {
		perr = errors.New("no Bluetooth controller")
	}
	b.setProbe(conn, adapter, powered, perr)
	if adapter != "" {
		// 在列出能力之前就要知道能不能拿到原始字节（能力参数 raw）
		b.openRaw(adapter)
	}
}

func (b *bluez) setProbe(conn *dbus.Conn, adapter dbus.ObjectPath, powered bool, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if conn != nil {
		b.conn = conn
	}
	b.adapter, b.powered = adapter, powered
	b.probedAt, b.probeErr = time.Now(), err
}

// connectSystemBus 连接系统总线。总线卡住时不让调用方一直等。
func connectSystemBus() (*dbus.Conn, error) {
	type result struct {
		conn *dbus.Conn
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		c, err := dbus.ConnectSystemBus(dbus.WithSignalHandler(dbus.NewSequentialSignalHandler()))
		ch <- result{c, err}
	}()
	select {
	case r := <-ch:
		return r.conn, r.err
	case <-time.After(probeTimeout):
		go func() {
			if r := <-ch; r.conn != nil {
				r.conn.Close()
			}
		}()
		return nil, errors.New("timed out")
	}
}

// watch 订阅 BlueZ 的信号，按到达的顺序在一个协程里处理，直到连接断开。
func (b *bluez) watch(conn *dbus.Conn) error {
	rules := [][]dbus.MatchOption{
		{dbus.WithMatchSender(bluezName), dbus.WithMatchInterface(ifaceProps), dbus.WithMatchMember("PropertiesChanged"), dbus.WithMatchPathNamespace("/org/bluez")},
		{dbus.WithMatchSender(bluezName), dbus.WithMatchInterface(ifaceObjMgr)},
		{dbus.WithMatchSender(bluezName), dbus.WithMatchInterface(ifaceDevice), dbus.WithMatchMember("Disconnected")},
		{dbus.WithMatchSender("org.freedesktop.DBus"), dbus.WithMatchInterface("org.freedesktop.DBus"), dbus.WithMatchMember("NameOwnerChanged"), dbus.WithMatchArg(0, bluezName)},
	}
	for _, rule := range rules {
		if err := conn.AddMatchSignal(rule...); err != nil {
			return err
		}
	}
	ch := make(chan *dbus.Signal, 256)
	conn.Signal(ch)
	go func() {
		for sig := range ch {
			b.handleSignal(sig)
		}
		b.busLost(conn)
	}()
	return nil
}

func managedObjects(ctx context.Context, conn *dbus.Conn) (map[dbus.ObjectPath]map[string]map[string]dbus.Variant, error) {
	var objs map[dbus.ObjectPath]map[string]map[string]dbus.Variant
	err := conn.Object(bluezName, "/").CallWithContext(ctx, ifaceObjMgr+".GetManagedObjects", 0).Store(&objs)
	return objs, err
}

// pickAdapter 挑一个控制器：开着的优先，同样的按路径排序（hci0 在前）。
func pickAdapter(objs map[dbus.ObjectPath]map[string]map[string]dbus.Variant) (dbus.ObjectPath, bool) {
	var paths []string
	for p, ifaces := range objs {
		if _, ok := ifaces[ifaceAdapter]; ok {
			paths = append(paths, string(p))
		}
	}
	sort.Strings(paths)
	for _, p := range paths {
		if powered, _ := variantBool(objs[dbus.ObjectPath(p)][ifaceAdapter]["Powered"]); powered {
			return dbus.ObjectPath(p), true
		}
	}
	if len(paths) > 0 {
		return dbus.ObjectPath(paths[0]), false
	}
	return "", false
}

func (b *bluez) handleSignal(sig *dbus.Signal) {
	switch sig.Name {
	case ifaceProps + ".PropertiesChanged":
		if len(sig.Body) < 2 {
			return
		}
		iface, _ := sig.Body[0].(string)
		changed, _ := sig.Body[1].(map[string]dbus.Variant)
		var invalidated []string
		if len(sig.Body) > 2 {
			invalidated, _ = sig.Body[2].([]string)
		}
		switch iface {
		case ifaceDevice:
			b.deviceChanged(sig.Path, changed, invalidated)
		case ifaceAdapter:
			b.adapterChanged(sig.Path, changed)
		case ifaceGattChar:
			if v, ok := changed["Value"]; ok {
				b.valueChanged(sig.Path, v)
			}
		}
	case ifaceObjMgr + ".InterfacesAdded":
		if len(sig.Body) < 2 {
			return
		}
		p, _ := sig.Body[0].(dbus.ObjectPath)
		ifaces, _ := sig.Body[1].(map[string]map[string]dbus.Variant)
		if props, ok := ifaces[ifaceAdapter]; ok {
			b.adapterAdded(p, props)
		}
		if props, ok := ifaces[ifaceDevice]; ok {
			b.deviceAdded(p, props)
		}
	case ifaceObjMgr + ".InterfacesRemoved":
		if len(sig.Body) < 2 {
			return
		}
		p, _ := sig.Body[0].(dbus.ObjectPath)
		ifaces, _ := sig.Body[1].([]string)
		for _, iface := range ifaces {
			switch iface {
			case ifaceAdapter:
				b.adapterRemoved(p)
			case ifaceDevice:
				b.mu.Lock()
				delete(b.cache, p)
				b.mu.Unlock()
				b.linkLost(p)
			}
		}
	case ifaceDevice + ".Disconnected":
		// BlueZ 先发这个信号，再发 Connected 的变化（src/device.c device_remove_connection）
		if len(sig.Body) < 1 {
			return
		}
		name, _ := sig.Body[0].(string)
		b.mu.Lock()
		if b.devices[sig.Path] != nil {
			b.reasons[sig.Path] = disconnectReason(name)
		}
		b.mu.Unlock()
	case "org.freedesktop.DBus.NameOwnerChanged":
		// bluetoothd 重启：对象、连接、扫描都没了；控制器重新出现时由 InterfacesAdded 接着扫描
		b.mu.Lock()
		b.adapter, b.powered, b.discovering = "", false, false
		b.probedAt = time.Time{}
		b.cache = map[dbus.ObjectPath]map[string]dbus.Variant{}
		lost := b.devicePathsLocked("")
		b.mu.Unlock()
		for _, p := range lost {
			b.linkLost(p)
		}
	}
}

// busLost 在 D-Bus 连接断开时调用：连接上的一切都不再有效。
func (b *bluez) busLost(conn *dbus.Conn) {
	b.mu.Lock()
	if b.conn != conn {
		b.mu.Unlock()
		return
	}
	b.conn = nil
	b.adapter, b.powered, b.discovering = "", false, false
	b.probedAt = time.Time{}
	lost := b.devicePathsLocked("")
	b.mu.Unlock()
	for _, p := range lost {
		b.linkLost(p)
	}
}

// devicePathsLocked 列出 prefix 之下的连接；调用时持有 mu。
func (b *bluez) devicePathsLocked(prefix dbus.ObjectPath) []dbus.ObjectPath {
	var paths []dbus.ObjectPath
	for p := range b.devices {
		if prefix == "" || strings.HasPrefix(string(p), string(prefix)+"/") {
			paths = append(paths, p)
		}
	}
	return paths
}

func (b *bluez) adapterAdded(p dbus.ObjectPath, props map[string]dbus.Variant) {
	powered, _ := variantBool(props["Powered"])
	b.mu.Lock()
	if b.adapter != "" && (b.powered || !powered) {
		b.mu.Unlock()
		return
	}
	b.adapter, b.powered = p, powered
	b.probedAt, b.probeErr = time.Now(), nil
	resume := powered && len(b.scanners) > 0 && !b.discovering
	b.mu.Unlock()
	// 控制器是后来才出现的：现在就确定能不能拿到原始字节（能力参数 raw）
	go b.openRaw(p)
	if resume {
		go b.resumeDiscovery()
	}
}

func (b *bluez) adapterRemoved(p dbus.ObjectPath) {
	b.mu.Lock()
	if b.adapter != p {
		b.mu.Unlock()
		return
	}
	b.adapter, b.powered, b.discovering = "", false, false
	b.probedAt = time.Time{}
	lost := b.devicePathsLocked(p)
	b.mu.Unlock()
	for _, d := range lost {
		b.linkLost(d)
	}
}

func (b *bluez) adapterChanged(p dbus.ObjectPath, changed map[string]dbus.Variant) {
	v, ok := changed["Powered"]
	if !ok {
		return
	}
	powered, _ := variantBool(v)
	b.mu.Lock()
	if b.adapter != p {
		b.mu.Unlock()
		return
	}
	b.powered = powered
	if !powered {
		// 关掉控制器时 BlueZ 结束所有的扫描
		b.discovering = false
	}
	resume := powered && len(b.scanners) > 0 && !b.discovering
	b.mu.Unlock()
	if resume {
		go b.resumeDiscovery()
	}
}

// resumeDiscovery 在控制器重新可用后接着为正在扫描的流扫描。
func (b *bluez) resumeDiscovery() {
	b.scanMu.Lock()
	defer b.scanMu.Unlock()
	b.mu.Lock()
	conn, adapter := b.conn, b.adapter
	need := len(b.scanners) > 0 && !b.discovering && conn != nil && adapter != "" && b.powered
	b.mu.Unlock()
	if need {
		if err := b.startDiscovery(conn, adapter); err != nil {
			log.Println("ble: cannot resume scanning:", err)
		}
	}
}

// StartScan 实现 Backend。BlueZ 的扫描总是主动的，active 为 false 时也一样（见 G1 文档）。
func (b *bluez) StartScan(sc Scanner, _ bool) error {
	conn, adapter, err := b.state()
	if err != nil {
		return Errorf(CodeFailed, "%s", err.Error())
	}
	b.scanMu.Lock()
	defer b.scanMu.Unlock()
	b.mu.Lock()
	b.scanners[sc] = true
	running := b.discovering
	b.mu.Unlock()
	if running {
		return nil
	}
	b.openRaw(adapter)
	if err := b.startDiscovery(conn, adapter); err != nil {
		b.mu.Lock()
		delete(b.scanners, sc)
		b.mu.Unlock()
		return err
	}
	return nil
}

// StopScan 实现 Backend。最后一条在扫描的流停下时结束我们的 StartDiscovery。
func (b *bluez) StopScan(sc Scanner) {
	b.scanMu.Lock()
	defer b.scanMu.Unlock()
	b.mu.Lock()
	if !b.scanners[sc] {
		b.mu.Unlock()
		return
	}
	delete(b.scanners, sc)
	stop := len(b.scanners) == 0 && b.discovering
	if stop {
		b.discovering = false
	}
	conn, adapter := b.conn, b.adapter
	b.mu.Unlock()
	if !stop || conn == nil || adapter == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	obj := conn.Object(bluezName, adapter)
	_ = obj.CallWithContext(ctx, ifaceAdapter+".StopDiscovery", 0).Err
	// 去掉我们的过滤条件，不影响别的程序的扫描
	_ = obj.CallWithContext(ctx, ifaceAdapter+".SetDiscoveryFilter", 0, map[string]dbus.Variant{}).Err
}

// startDiscovery 开始只扫 LE 的扫描。DuplicateData 让 BlueZ 每收到一次广播都更新厂商与服务数据，
// 而不是和上一次的合并（D-Bus 回退路径要靠它）；设了过滤条件之后 RSSI 也不再按 8 dBm 的门限节流。
func (b *bluez) startDiscovery(conn *dbus.Conn, adapter dbus.ObjectPath) error {
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	obj := conn.Object(bluezName, adapter)
	filter := map[string]dbus.Variant{"Transport": dbus.MakeVariant("le"), "DuplicateData": dbus.MakeVariant(true)}
	if err := obj.CallWithContext(ctx, ifaceAdapter+".SetDiscoveryFilter", 0, filter).Err; err != nil {
		// 较老的 BlueZ 不认识 DuplicateData
		delete(filter, "DuplicateData")
		_ = obj.CallWithContext(ctx, ifaceAdapter+".SetDiscoveryFilter", 0, filter).Err
	}
	if err := obj.CallWithContext(ctx, ifaceAdapter+".StartDiscovery", 0).Err; err != nil && !isDBusError(err, "org.bluez.Error.InProgress") {
		return b.callError(ctx, err)
	}
	b.mu.Lock()
	b.discovering = true
	raw := b.raw
	b.mu.Unlock()
	if raw == nil {
		b.primeCache(conn, adapter)
	}
	return nil
}

// openRaw 打开 mgmt 套接字（每个进程试一次）。权限不够或内核不支持时广播改由 Device1 属性拼出。
func (b *bluez) openRaw(adapter dbus.ObjectPath) {
	index := adapterIndex(string(adapter))
	if index < 0 {
		return
	}
	b.mu.Lock()
	if b.rawTried {
		b.mu.Unlock()
		return
	}
	b.rawTried = true
	b.mu.Unlock()
	m, err := openMgmt(uint16(index))
	if err != nil {
		log.Printf("ble: raw advertisements are not available (%v); rebuilding them from BlueZ properties", err)
		return
	}
	b.mu.Lock()
	b.raw = m
	b.mu.Unlock()
	go func() {
		m.run(func(index uint16, adv *Advertisement) {
			b.mu.Lock()
			current := adapterIndex(string(b.adapter)) == int(index)
			scanning := len(b.scanners) > 0
			b.mu.Unlock()
			if current && scanning {
				b.publish(adv)
			}
		})
		b.mu.Lock()
		if b.raw == m {
			b.raw = nil
		}
		b.mu.Unlock()
	}()
}

// publish 把一次广播交给每一条在扫描的流。单独到来的扫描应答配上这个地址最近一份广播（§6.6）。
func (b *bluez) publish(adv *Advertisement) {
	b.mu.Lock()
	if len(b.seen) >= seenLimit {
		b.seen = map[string]seenAdv{}
	}
	if len(adv.Data) == 0 && adv.ScanResponse != nil {
		if last, ok := b.seen[adv.Address]; ok {
			adv.Data = last.data
		}
	} else {
		b.seen[adv.Address] = seenAdv{addressType: adv.AddressType, data: adv.Data}
	}
	b.mu.Unlock()
	if !b.dedup.fresh(adv) {
		return
	}
	b.mu.Lock()
	scanners := make([]Scanner, 0, len(b.scanners))
	for sc := range b.scanners {
		scanners = append(scanners, sc)
	}
	b.mu.Unlock()
	for _, sc := range scanners {
		sc.Advertisement(adv)
	}
}

// primeCache 记下 BlueZ 已经知道的设备的属性：它们再次被扫到时 BlueZ 只发变了的属性。
func (b *bluez) primeCache(conn *dbus.Conn, adapter dbus.ObjectPath) {
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	objs, err := managedObjects(ctx, conn)
	if err != nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for p, ifaces := range objs {
		props, ok := ifaces[ifaceDevice]
		if !ok || !strings.HasPrefix(string(p), string(adapter)+"/") || len(b.cache) >= deviceCacheLimit {
			continue
		}
		b.cache[p] = props
	}
}

// advTriggers 是表示"刚收到一次广播"的 Device1 属性。
var advTriggers = []string{"RSSI", "ManufacturerData", "ServiceData", "AdvertisingData"}

// fallbackLocked 报告 p 这个设备的属性变化要不要拼成广播：没有原始字节、有流在扫描、
// 设备在当前的控制器下。调用时持有 mu。
func (b *bluez) fallbackLocked(p dbus.ObjectPath) bool {
	return b.raw == nil && len(b.scanners) > 0 && b.adapter != "" && strings.HasPrefix(string(p), string(b.adapter)+"/")
}

func (b *bluez) deviceAdded(p dbus.ObjectPath, props map[string]dbus.Variant) {
	b.mu.Lock()
	fallback := b.fallbackLocked(p)
	if fallback && len(b.cache) < deviceCacheLimit {
		b.cache[p] = props
	}
	b.mu.Unlock()
	if fallback {
		b.publishFromProps(props)
	}
}

func (b *bluez) deviceChanged(p dbus.ObjectPath, changed map[string]dbus.Variant, invalidated []string) {
	if v, ok := changed["Connected"]; ok {
		if connected, _ := variantBool(v); !connected {
			b.linkLost(p)
		}
	}
	triggered := false
	for _, k := range advTriggers {
		if _, ok := changed[k]; ok {
			triggered = true
			break
		}
	}
	b.mu.Lock()
	if !b.fallbackLocked(p) {
		b.mu.Unlock()
		return
	}
	props, known := b.cache[p]
	if !known {
		// 扫描开始之后才有的变化，又不是新设备：取一次全部属性
		fetch := triggered && !b.fetching[p] && b.conn != nil
		if fetch {
			b.fetching[p] = true
		}
		conn := b.conn
		b.mu.Unlock()
		if fetch {
			go b.fetchDevice(conn, p)
		}
		return
	}
	merged := make(map[string]dbus.Variant, len(props)+len(changed))
	for k, v := range props {
		merged[k] = v
	}
	for k, v := range changed {
		merged[k] = v
	}
	// 扫描停下时 BlueZ 作废 RSSI 等属性：不能拿旧值拼广播
	for _, k := range invalidated {
		delete(merged, k)
	}
	b.cache[p] = merged
	b.mu.Unlock()
	if triggered {
		b.publishFromProps(merged)
	}
}

func (b *bluez) fetchDevice(conn *dbus.Conn, p dbus.ObjectPath) {
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	var props map[string]dbus.Variant
	err := conn.Object(bluezName, p).CallWithContext(ctx, ifaceProps+".GetAll", 0, ifaceDevice).Store(&props)
	b.mu.Lock()
	delete(b.fetching, p)
	ok := err == nil && b.raw == nil && len(b.cache) < deviceCacheLimit
	if ok {
		b.cache[p] = props
	}
	b.mu.Unlock()
	if ok {
		b.publishFromProps(props)
	}
}

// publishFromProps 用 Device1 的属性拼出一次广播（拿不到原始字节时）。
func (b *bluez) publishFromProps(props map[string]dbus.Variant) {
	if adv, ok := advFromProps(props); ok {
		b.publish(adv)
	}
}

// advFromProps 把 Device1 的属性拼成一次广播；没有 RSSI（不是刚扫到的）时返回 false。
func advFromProps(props map[string]dbus.Variant) (*Advertisement, bool) {
	address, _ := props["Address"].Value().(string)
	addressType, _ := props["AddressType"].Value().(string)
	rssi, hasRSSI := props["RSSI"].Value().(int16)
	address, okAddress := normalizeAddress(address)
	if !hasRSSI || !okAddress || (addressType != AddressPublic && addressType != AddressRandom) {
		return nil, false
	}
	f := advFields{}
	f.Flags, _ = props["AdvertisingFlags"].Value().([]byte)
	f.Name, _ = props["Name"].Value().(string)
	f.UUIDs, _ = props["UUIDs"].Value().([]string)
	if tx, ok := props["TxPower"].Value().(int16); ok {
		v := int(tx)
		f.TxPower = &v
	}
	if appearance, ok := props["Appearance"].Value().(uint16); ok {
		f.Appearance = &appearance
	}
	if md, ok := props["ManufacturerData"].Value().(map[uint16]dbus.Variant); ok {
		f.ManufacturerData = map[uint16][]byte{}
		for id, v := range md {
			if data, ok := v.Value().([]byte); ok {
				f.ManufacturerData[id] = data
			}
		}
	}
	if sd, ok := props["ServiceData"].Value().(map[string]dbus.Variant); ok {
		f.ServiceData = map[string][]byte{}
		for u, v := range sd {
			if data, ok := v.Value().([]byte); ok {
				f.ServiceData[u] = data
			}
		}
	}
	if other, ok := props["AdvertisingData"].Value().(map[byte]dbus.Variant); ok {
		f.Other = map[byte][]byte{}
		for t, v := range other {
			if data, ok := v.Value().([]byte); ok {
				f.Other[t] = data
			}
		}
	}
	connectable := true
	if v, ok := props["Connectable"].Value().(bool); ok {
		connectable = v
	}
	return &Advertisement{
		Address:     address,
		AddressType: addressType,
		RSSI:        int(rssi),
		Data:        f.encode(),
		Connectable: connectable,
	}, true
}

// Connect 实现 Backend。同一设备只建立一条物理连接，多个 conn 共用；连接数按物理连接计。
func (b *bluez) Connect(ctx context.Context, address, addressType string, events LinkEvents) (Link, error) {
	conn, adapter, err := b.state()
	if err != nil {
		return nil, Errorf(CodeFailed, "%s", err.Error())
	}
	p := dbus.ObjectPath(devicePath(string(adapter), address))
	if addressType == "" {
		// 省略时用最近一次广播里的类型；BlueZ 已经认识这个设备时它自己知道，用不着
		b.mu.Lock()
		addressType = b.seen[address].addressType
		b.mu.Unlock()
	}
	for {
		b.mu.Lock()
		dev := b.devices[p]
		switch {
		case dev == nil:
			if len(b.devices) >= defaultConnections {
				b.mu.Unlock()
				return nil, Errorf(CodeBusy, "the gateway already keeps %d connections", defaultConnections)
			}
			dev = &device{
				path:    p,
				address: address,
				ready:   make(chan struct{}),
				gone:    make(chan struct{}),
				users:   map[*link]bool{},
				subs:    map[dbus.ObjectPath]*subscription{},
			}
			b.devices[p] = dev
			b.mu.Unlock()
			err := b.connectDevice(ctx, conn, adapter, dev, addressType)
			b.mu.Lock()
			if err == nil && dev.dropped {
				err = Errorf(CodeFailed, "%s disconnected right after connecting", address)
			}
			dev.err = err
			if err != nil && b.devices[p] == dev {
				delete(b.devices, p)
			}
			close(dev.ready)
			b.mu.Unlock()
			if err != nil {
				dev.markGone()
				return nil, err
			}
		case dev.closing:
			// 上一个用户正在断开它：等断开完了再连
			b.mu.Unlock()
			select {
			case <-dev.gone:
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		default:
			b.mu.Unlock()
		}
		select {
		case <-dev.ready:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		b.mu.Lock()
		if dev.err != nil {
			b.mu.Unlock()
			return nil, dev.err
		}
		if b.devices[p] != dev || dev.closing {
			// 刚连上就断了，或者正在被断开：重来
			b.mu.Unlock()
			continue
		}
		l := &link{b: b, dev: dev, events: events, mtu: dev.mtu, subs: map[dbus.ObjectPath]bool{}}
		dev.users[l] = true
		b.mu.Unlock()
		return l, nil
	}
}

// connectDevice 建立物理连接并等服务发现完成。BlueZ 还不认识这个设备时用 Adapter1.ConnectDevice
// 直接连（BlueZ 5.49 起，较老的版本要给 bluetoothd 加 -E）。
func (b *bluez) connectDevice(ctx context.Context, conn *dbus.Conn, adapter dbus.ObjectPath, dev *device, addressType string) error {
	obj := conn.Object(bluezName, dev.path)
	connected, err := getBool(ctx, obj, ifaceDevice, "Connected")
	switch {
	case err != nil && isDBusError(err, "org.freedesktop.DBus.Error.UnknownObject", "org.freedesktop.DBus.Error.UnknownMethod", "org.freedesktop.DBus.Error.InvalidArgs"):
		if addressType == "" {
			// ConnectDevice 不给类型时按经典蓝牙连
			return Errorf(CodeFailed, "the address type of %s is unknown; scan for it first or give addressType", dev.address)
		}
		params := map[string]dbus.Variant{"Address": dbus.MakeVariant(dev.address), "AddressType": dbus.MakeVariant(addressType)}
		var created dbus.ObjectPath
		err := conn.Object(bluezName, adapter).CallWithContext(ctx, ifaceAdapter+".ConnectDevice", 0, params).Store(&created)
		if err != nil {
			if isDBusError(err, "org.freedesktop.DBus.Error.UnknownMethod") {
				return Errorf(CodeFailed, "BlueZ has not seen %s yet; scan for it first", dev.address)
			}
			b.abortConnect(conn, dev.path)
			return b.callError(ctx, err)
		}
	case err != nil:
		return b.callError(ctx, err)
	case connected:
		dev.external = true
	default:
		if err := obj.CallWithContext(ctx, ifaceDevice+".Connect", 0).Err; err != nil && !isDBusError(err, "org.bluez.Error.AlreadyConnected") {
			b.abortConnect(conn, dev.path)
			return b.callError(ctx, err)
		}
	}
	for {
		connected, err := getBool(ctx, obj, ifaceDevice, "Connected")
		if err == nil && !connected && ctx.Err() == nil {
			return Errorf(CodeFailed, "%s disconnected during service discovery", dev.address)
		}
		if resolved, err := getBool(ctx, obj, ifaceDevice, "ServicesResolved"); err == nil && resolved {
			break
		}
		select {
		case <-ctx.Done():
			if !dev.external {
				b.abortConnect(conn, dev.path)
			}
			return ctx.Err()
		case <-time.After(servicesPoll):
		}
	}
	attrs, err := loadAttrs(ctx, conn, dev.path)
	if err != nil {
		if !dev.external {
			b.abortConnect(conn, dev.path)
		}
		return b.callError(ctx, err)
	}
	b.mu.Lock()
	dev.attrs = attrs
	dev.mtu = attrs.mtu
	b.mu.Unlock()
	return nil
}

// abortConnect 放弃一次连接（超时或出错之后）：Device1.Disconnect 也会取消正在进行的连接。
func (b *bluez) abortConnect(conn *dbus.Conn, p dbus.ObjectPath) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
		defer cancel()
		_ = conn.Object(bluezName, p).CallWithContext(ctx, ifaceDevice+".Disconnect", 0).Err
	}()
}

// linkLost 在设备断开（或消失）时调用：通知这条物理连接上的每一个 conn。
func (b *bluez) linkLost(p dbus.ObjectPath) {
	b.mu.Lock()
	dev := b.devices[p]
	if dev == nil {
		b.mu.Unlock()
		return
	}
	select {
	case <-dev.ready:
	default:
		// 还在连接中：连接过程结束时按失败处理
		dev.dropped = true
		b.mu.Unlock()
		return
	}
	delete(b.devices, p)
	reason := b.reasons[p]
	delete(b.reasons, p)
	var users []*link
	for l := range dev.users {
		if !l.closed {
			users = append(users, l)
		}
		l.closed = true
		l.subs = nil
	}
	dev.users = map[*link]bool{}
	subs := dev.subs
	dev.subs = map[dbus.ObjectPath]*subscription{}
	for cp := range subs {
		delete(b.notifying, cp)
	}
	conn := b.conn
	b.mu.Unlock()
	dev.markGone()
	for _, l := range users {
		l.events.Disconnected(reason)
	}
	for _, sub := range subs {
		go b.release(conn, sub)
	}
}

// loadAttrs 从 BlueZ 的对象树里读出一个设备的 GATT 数据库。句柄取自对象路径：
// 服务是起始句柄，特征是声明的句柄（特征值 = 声明 + 1），描述符就是它自己的句柄。
// 只列主服务（§6.6），次服务里的属性也就不能按句柄访问。
// 被 BlueZ 插件占用的服务（例如电池服务 0x180F）BlueZ 默认不导出，这里也就看不到。
func loadAttrs(ctx context.Context, conn *dbus.Conn, devPath dbus.ObjectPath) (*attrTable, error) {
	objs, err := managedObjects(ctx, conn)
	if err != nil {
		return nil, err
	}
	type charInfo struct {
		Characteristic
		path  dbus.ObjectPath
		flags []string
	}
	type svcInfo struct {
		Service
		chars []*charInfo
	}
	services := map[dbus.ObjectPath]*svcInfo{}
	chars := map[dbus.ObjectPath]*charInfo{}
	table := &attrTable{byHandle: map[uint16]attr{}, mtu: defaultMTU}
	prefix := string(devPath) + "/"
	for p, ifaces := range objs {
		if !strings.HasPrefix(string(p), prefix) {
			continue
		}
		if props, ok := ifaces[ifaceGattSvc]; ok {
			if primary, ok := props["Primary"].Value().(bool); ok && !primary {
				continue
			}
			if h, ok := handleFromPath(string(p), "service"); ok {
				u, _ := props["UUID"].Value().(string)
				services[p] = &svcInfo{Service: Service{UUID: normalizeUUID(u), Start: h, End: h}}
			}
		}
	}
	for p, ifaces := range objs {
		props, ok := ifaces[ifaceGattChar]
		if !ok || !strings.HasPrefix(string(p), prefix) {
			continue
		}
		decl, ok := handleFromPath(string(p), "char")
		svc := services[dbus.ObjectPath(path.Dir(string(p)))]
		if !ok || decl == 0xffff || svc == nil {
			continue
		}
		u, _ := props["UUID"].Value().(string)
		flags, _ := props["Flags"].Value().([]string)
		c := &charInfo{
			Characteristic: Characteristic{UUID: normalizeUUID(u), Handle: decl + 1, Properties: gattProperties(flags), Descriptors: []Descriptor{}},
			path:           p,
			flags:          flags,
		}
		if mtu, ok := props["MTU"].Value().(uint16); ok && int(mtu) > table.mtu {
			table.mtu = int(mtu)
		}
		chars[p] = c
		svc.chars = append(svc.chars, c)
		table.byHandle[c.Handle] = attr{path: p, iface: ifaceGattChar, uuid: c.UUID, flags: flags}
	}
	for p, ifaces := range objs {
		props, ok := ifaces[ifaceGattDesc]
		if !ok || !strings.HasPrefix(string(p), prefix) {
			continue
		}
		h, ok := handleFromPath(string(p), "desc")
		c := chars[dbus.ObjectPath(path.Dir(string(p)))]
		if !ok || c == nil {
			continue
		}
		u, _ := props["UUID"].Value().(string)
		c.Descriptors = append(c.Descriptors, Descriptor{UUID: normalizeUUID(u), Handle: h})
		table.byHandle[h] = attr{path: p, iface: ifaceGattDesc, uuid: normalizeUUID(u)}
		if normalizeUUID(u) == cccdUUID {
			a := table.byHandle[c.Handle]
			a.cccd = true
			table.byHandle[c.Handle] = a
		}
	}
	for _, svc := range services {
		sort.Slice(svc.chars, func(i, j int) bool { return svc.chars[i].Handle < svc.chars[j].Handle })
		svc.Characteristics = []Characteristic{}
		for _, c := range svc.chars {
			sort.Slice(c.Descriptors, func(i, j int) bool { return c.Descriptors[i].Handle < c.Descriptors[j].Handle })
			// BlueZ 不给服务的结束句柄：取服务里最后一个属性的句柄
			if c.Handle > svc.End {
				svc.End = c.Handle
			}
			for _, d := range c.Descriptors {
				if d.Handle > svc.End {
					svc.End = d.Handle
				}
			}
			svc.Characteristics = append(svc.Characteristics, c.Characteristic)
		}
		table.services = append(table.services, svc.Service)
	}
	sort.Slice(table.services, func(i, j int) bool { return table.services[i].Start < table.services[j].Start })
	return table, nil
}

// MTU 实现 Link。
func (l *link) MTU() int { return l.mtu }

// Services 实现 Link：每次都重新读 BlueZ 的对象树（对端的服务可能变了）。
func (l *link) Services(ctx context.Context) ([]Service, error) {
	conn, err := l.live()
	if err != nil {
		return nil, err
	}
	attrs, err := loadAttrs(ctx, conn, l.dev.path)
	if err != nil {
		return nil, l.b.callError(ctx, err)
	}
	l.b.mu.Lock()
	l.dev.attrs = attrs
	l.b.mu.Unlock()
	return attrs.services, nil
}

// live 返回 D-Bus 连接；这个 conn 已经断开时返回 not_connected。
func (l *link) live() (*dbus.Conn, error) {
	l.b.mu.Lock()
	defer l.b.mu.Unlock()
	if l.closed || l.b.conn == nil {
		return nil, Errorf(CodeNotConnected, "%s is not connected", l.dev.address)
	}
	return l.b.conn, nil
}

// lookup 按句柄找到特征值或描述符；找不到时重读一次对象树。
func (l *link) lookup(ctx context.Context, handle uint16) (attr, *dbus.Conn, error) {
	conn, err := l.live()
	if err != nil {
		return attr{}, nil, err
	}
	l.b.mu.Lock()
	a, ok := l.dev.attrs.byHandle[handle]
	l.b.mu.Unlock()
	if ok {
		return a, conn, nil
	}
	if _, err := l.Services(ctx); err != nil {
		return attr{}, nil, err
	}
	l.b.mu.Lock()
	a, ok = l.dev.attrs.byHandle[handle]
	l.b.mu.Unlock()
	if !ok {
		return attr{}, nil, ATTError(attInvalidHandle, fmt.Sprintf("no characteristic value or descriptor with handle 0x%04x is exported by BlueZ", handle))
	}
	return a, conn, nil
}

// Read 实现 Link。
func (l *link) Read(ctx context.Context, handle uint16) ([]byte, error) {
	a, conn, err := l.lookup(ctx, handle)
	if err != nil {
		return nil, err
	}
	var value []byte
	if err := conn.Object(bluezName, a.path).CallWithContext(ctx, a.iface+".ReadValue", 0, map[string]dbus.Variant{}).Store(&value); err != nil {
		return nil, l.b.callError(ctx, err)
	}
	return value, nil
}

// Write 实现 Link。
func (l *link) Write(ctx context.Context, handle uint16, value []byte, withResponse bool) error {
	a, conn, err := l.lookup(ctx, handle)
	if err != nil {
		return err
	}
	options := map[string]dbus.Variant{}
	if a.iface == ifaceGattChar {
		kind := "request"
		if !withResponse {
			kind = "command"
		}
		options["type"] = dbus.MakeVariant(kind)
	} else if a.uuid == cccdUUID {
		return Errorf(CodeFailed, "BlueZ does not let clients write the client characteristic configuration descriptor; use subscribe")
	}
	if err := conn.Object(bluezName, a.path).CallWithContext(ctx, a.iface+".WriteValue", 0, value, options).Err; err != nil {
		return l.b.callError(ctx, err)
	}
	return nil
}

// Subscribe 实现 Link。indicate 只是偏好（§6.6）：不要指示、特征又能通知时用 AcquireNotify
// （通知经一个套接字到达，读值不会被当成通知）；其余情况或 AcquireNotify 不可用时用 StartNotify。
// 两样都支持的特征 BlueZ 总是选通知，选不了指示。
func (l *link) Subscribe(ctx context.Context, handle uint16, enable, indicate bool) error {
	a, conn, err := l.lookup(ctx, handle)
	if err != nil {
		return err
	}
	if a.iface != ifaceGattChar {
		return Errorf(CodeBadRequest, "handle 0x%04x is a descriptor, not a characteristic value", handle)
	}
	dev := l.dev
	dev.subMu.Lock()
	defer dev.subMu.Unlock()
	if !enable {
		l.b.unsubscribe(conn, l, a.path)
		return nil
	}
	canNotify, canIndicate := hasFlag(a.flags, "notify"), hasFlag(a.flags, "indicate")
	if !canNotify && !canIndicate {
		return Errorf(CodeFailed, "characteristic 0x%04x supports neither notify nor indicate", handle)
	}
	if !a.cccd {
		return Errorf(CodeFailed, "characteristic 0x%04x has no client characteristic configuration descriptor", handle)
	}
	b := l.b
	b.mu.Lock()
	if l.closed {
		b.mu.Unlock()
		return Errorf(CodeNotConnected, "%s is not connected", dev.address)
	}
	if sub := dev.subs[a.path]; sub != nil {
		sub.users[l] = true
		l.subs[a.path] = true
		b.mu.Unlock()
		return nil
	}
	b.mu.Unlock()

	sub := &subscription{char: a.path, handle: handle, users: map[*link]bool{}}
	obj := conn.Object(bluezName, a.path)
	if canNotify && !(indicate && canIndicate) && conn.SupportsUnixFDs() {
		var fd dbus.UnixFD
		var mtu uint16
		if err := obj.CallWithContext(ctx, ifaceGattChar+".AcquireNotify", 0, map[string]dbus.Variant{}).Store(&fd, &mtu); err == nil {
			_ = unix.SetNonblock(int(fd), true)
			sub.file = os.NewFile(uintptr(fd), "ble-notify")
		} else if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	if sub.file == nil {
		if err := obj.CallWithContext(ctx, ifaceGattChar+".StartNotify", 0).Err; err != nil {
			return b.callError(ctx, err)
		}
	}
	b.mu.Lock()
	if l.closed || b.devices[dev.path] != dev {
		b.mu.Unlock()
		b.release(conn, sub)
		return Errorf(CodeNotConnected, "%s is not connected", dev.address)
	}
	sub.users[l] = true
	l.subs[a.path] = true
	dev.subs[a.path] = sub
	if sub.file == nil {
		b.notifying[a.path] = sub
	}
	b.mu.Unlock()
	if sub.file != nil {
		go b.readNotifications(sub)
	}
	return nil
}

// unsubscribe 让 l 不再收到 charPath 的通知；没有别的订阅者时关掉通知。调用时持有 dev.subMu。
func (b *bluez) unsubscribe(conn *dbus.Conn, l *link, charPath dbus.ObjectPath) {
	b.mu.Lock()
	delete(l.subs, charPath)
	sub := l.dev.subs[charPath]
	if sub == nil {
		b.mu.Unlock()
		return
	}
	delete(sub.users, l)
	last := len(sub.users) == 0
	if last {
		delete(l.dev.subs, charPath)
		delete(b.notifying, charPath)
	}
	b.mu.Unlock()
	if last {
		b.release(conn, sub)
	}
}

// release 关掉一个订阅：关闭 AcquireNotify 的套接字（BlueZ 随之关掉通知），或者 StopNotify。
func (b *bluez) release(conn *dbus.Conn, sub *subscription) {
	if sub.file != nil {
		sub.file.Close()
		return
	}
	if conn == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	_ = conn.Object(bluezName, sub.char).CallWithContext(ctx, ifaceGattChar+".StopNotify", 0).Err
}

// readNotifications 读 AcquireNotify 的套接字：每读一次是一条通知，直到套接字关闭。
func (b *bluez) readNotifications(sub *subscription) {
	buf := make([]byte, notifyBuffer)
	for {
		n, err := sub.file.Read(buf)
		if err != nil {
			return
		}
		b.deliver(sub, append([]byte(nil), buf[:n]...))
	}
}

// valueChanged 处理 StartNotify 打开的订阅：通知表现为特征的 Value 属性变化。
func (b *bluez) valueChanged(p dbus.ObjectPath, v dbus.Variant) {
	value, ok := v.Value().([]byte)
	if !ok {
		return
	}
	b.mu.Lock()
	sub := b.notifying[p]
	b.mu.Unlock()
	if sub != nil {
		b.deliver(sub, value)
	}
}

func (b *bluez) deliver(sub *subscription, value []byte) {
	b.mu.Lock()
	users := make([]*link, 0, len(sub.users))
	for l := range sub.users {
		if !l.closed {
			users = append(users, l)
		}
	}
	b.mu.Unlock()
	for _, l := range users {
		l.events.Notification(sub.handle, value)
	}
}

// Close 实现 Link：退掉这个 conn 的订阅；设备没有别的用户、又是我们连上的，就断开它。
func (l *link) Close() {
	b, dev := l.b, l.dev
	dev.subMu.Lock()
	b.mu.Lock()
	if l.closed {
		b.mu.Unlock()
		dev.subMu.Unlock()
		return
	}
	l.closed = true
	var released []*subscription
	for cp := range l.subs {
		sub := dev.subs[cp]
		if sub == nil {
			continue
		}
		delete(sub.users, l)
		if len(sub.users) == 0 {
			delete(dev.subs, cp)
			delete(b.notifying, cp)
			released = append(released, sub)
		}
	}
	l.subs = nil
	delete(dev.users, l)
	last := len(dev.users) == 0 && b.devices[dev.path] == dev && !dev.closing
	if last {
		dev.closing = true
	}
	conn := b.conn
	b.mu.Unlock()
	for _, sub := range released {
		b.release(conn, sub)
	}
	dev.subMu.Unlock()
	if !last {
		return
	}
	if !dev.external && conn != nil {
		ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
		_ = conn.Object(bluezName, dev.path).CallWithContext(ctx, ifaceDevice+".Disconnect", 0).Err
		cancel()
	}
	b.mu.Lock()
	if b.devices[dev.path] == dev {
		delete(b.devices, dev.path)
		delete(b.reasons, dev.path)
	}
	b.mu.Unlock()
	dev.markGone()
}

// callError 把一次 D-Bus 调用的错误归到协议的错误代码；ctx 到期时一律按超时算。
func (b *bluez) callError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var de dbus.Error
	if errors.As(err, &de) {
		message, _ := firstString(de.Body)
		return mapBlueZError(de.Name, message)
	}
	return Errorf(CodeFailed, "%s", err.Error())
}

func isDBusError(err error, names ...string) bool {
	var de dbus.Error
	if !errors.As(err, &de) {
		return false
	}
	for _, n := range names {
		if de.Name == n {
			return true
		}
	}
	return false
}

func firstString(body []interface{}) (string, bool) {
	if len(body) == 0 {
		return "", false
	}
	s, ok := body[0].(string)
	return s, ok
}

func getBool(ctx context.Context, obj dbus.BusObject, iface, name string) (bool, error) {
	var v dbus.Variant
	if err := obj.CallWithContext(ctx, ifaceProps+".Get", 0, iface, name).Store(&v); err != nil {
		return false, err
	}
	b, ok := v.Value().(bool)
	if !ok {
		return false, fmt.Errorf("%s.%s is not a boolean", iface, name)
	}
	return b, nil
}

func variantBool(v dbus.Variant) (bool, bool) {
	b, ok := v.Value().(bool)
	return b, ok
}
