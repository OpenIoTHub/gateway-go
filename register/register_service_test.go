package register

import (
	"net"
	"testing"
)

func TestRegisterServiceReplacesSameInstance(t *testing.T) {
	orig := registeredServices
	registeredServices = nil
	t.Cleanup(func() { registeredServices = orig })

	add := func(instance string, port int) {
		if err := RegisterService(instance, "_http._tcp", "local", "localhost", port,
			[]string{"name=x"}, 0, []net.IP{net.ParseIP("127.0.0.1")}, nil); err != nil {
			t.Fatal(err)
		}
	}
	add("localhost-gateway-go", 34323)
	add("localhost-alist", 5244)
	// 宿主 App 和本库各注册一遍、或者 App 重新进入前台再注册：应当替换而不是多出一条
	add("localhost-gateway-go", 8080)

	if len(registeredServices) != 2 {
		t.Fatalf("期望 2 条，得到 %d: %+v", len(registeredServices), registeredServices)
	}
	if registeredServices[0].Instance != "localhost-gateway-go" || registeredServices[0].Port != 8080 {
		t.Fatalf("重复注册没有替换原条目: %+v", registeredServices[0])
	}
}
