package fingerprint

import "testing"

const goStack = `goroutine 41 [running]:
github.com/acme/shop/internal/pricing.(*Calculator).ApplyDiscount(0x0, 0xc000123)
	/app/internal/pricing/discount.go:57 +0x1d
github.com/acme/shop/internal/orders.(*Service).Create(0xc0001, {0x10, 0x20})
	/app/internal/orders/create.go:112 +0x2a4
net/http.HandlerFunc.ServeHTTP(0x0?, {0x0?, 0x0?}, 0x0?)
	/usr/local/go/src/net/http/server.go:2220 +0x29
`

func TestGoStackFramesAndPaths(t *testing.T) {
	frames, lang := ParseFrames(goStack)
	if lang != "go" || len(frames) != 3 {
		t.Fatalf("lang=%q frames=%d", lang, len(frames))
	}
	sig := Compute("runtime error: invalid memory address or nil pointer dereference", goStack, Options{})
	if len(sig.Frames) != 2 {
		t.Fatalf("want 2 in-app frames, got %+v", sig.Frames)
	}
	if sig.Frames[0].File != "internal/pricing/discount.go" {
		t.Fatalf("path not made repo-relative: %q", sig.Frames[0].File)
	}
	if sig.Frames[0].Line != 57 {
		t.Fatalf("line = %d", sig.Frames[0].Line)
	}
}

func TestLineNumbersDoNotChangeFingerprint(t *testing.T) {
	moved := `goroutine 9 [running]:
github.com/acme/shop/internal/pricing.(*Calculator).ApplyDiscount(0x0, 0xc000999)
	/app/internal/pricing/discount.go:61 +0x1d
github.com/acme/shop/internal/orders.(*Service).Create(0xc0001, {0x10, 0x20})
	/app/internal/orders/create.go:118 +0x2a4
`
	a := Compute("nil pointer dereference", goStack, Options{})
	b := Compute("nil pointer dereference", moved, Options{})
	if a.ID != b.ID {
		t.Fatalf("same error got different ids: %s vs %s", a.ID, b.ID)
	}
}

func TestDifferentFunctionsDiffer(t *testing.T) {
	other := `goroutine 9 [running]:
github.com/acme/shop/internal/pricing.(*Calculator).Total(0x0)
	/app/internal/pricing/total.go:20 +0x1d
`
	a := Compute("nil pointer dereference", goStack, Options{})
	b := Compute("nil pointer dereference", other, Options{})
	if a.ID == b.ID {
		t.Fatal("different code paths should not share a fingerprint")
	}
}

func TestNormalizeMessage(t *testing.T) {
	cases := map[string]string{
		`order 8f14e45f-ceea-467a-9575-6a7f2c1b9d3e not found`:   "order <uuid> not found",
		`timeout after 3000ms calling 10.0.4.12:5432`:            "timeout after <n> calling <ip>",
		`user "dana@example.com" has 3 pending carts`:            "user <str> has <n> pending carts",
		`bad pointer 0xc000a1b2c3`:                               "bad pointer <hex>",
		"first line\nsecond line is ignored":                     "first line",
		`invalid sku 'SKU-991' for warehouse 12`:                 "invalid sku <str> for warehouse <n>",
		`token 4a7d1ed414474e4033ac29ccb8653d9b rejected by api`: "token <hex> rejected by api",
	}
	for in, want := range cases {
		if got := NormalizeMessage(in); got != want {
			t.Errorf("NormalizeMessage(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPythonTraceback(t *testing.T) {
	tb := `Traceback (most recent call last):
  File "/usr/lib/python3.12/site-packages/flask/app.py", line 880, in full_dispatch_request
  File "/app/shop/orders/views.py", line 88, in create_order
  File "/app/shop/pricing/discounts.py", line 41, in apply
KeyError: 'coupon'`
	sig := Compute("KeyError: 'coupon'", tb, Options{StripPrefixes: []string{"/app/"}})
	if sig.Language != "python" {
		t.Fatalf("language = %q", sig.Language)
	}
	if len(sig.Frames) != 2 || sig.Frames[0].File != "shop/pricing/discounts.py" || sig.Frames[0].Func != "apply" {
		t.Fatalf("frames = %+v", sig.Frames)
	}
}

func TestJavaAndNode(t *testing.T) {
	java := `java.lang.IllegalStateException: cart is closed
	at com.acme.shop.Cart.add(Cart.java:42)
	at com.acme.shop.CartController.post(CartController.java:19)
	at java.base/java.lang.Thread.run(Thread.java:1583)`
	sig := Compute("IllegalStateException: cart is closed", java, Options{})
	if sig.Language != "java" || len(sig.Frames) != 2 || sig.Frames[0].Func != "com.acme.shop.Cart.add" {
		t.Fatalf("java frames = %+v (%s)", sig.Frames, sig.Language)
	}
	node := `TypeError: Cannot read properties of undefined (reading 'id')
    at createOrder (/srv/app/src/orders.js:42:13)
    at Layer.handle (/srv/app/node_modules/express/lib/router/layer.js:95:5)`
	sig = Compute("TypeError: Cannot read properties of undefined", node, Options{})
	if sig.Language != "node" || len(sig.Frames) != 1 || sig.Frames[0].File != "src/orders.js" {
		t.Fatalf("node frames = %+v (%s)", sig.Frames, sig.Language)
	}
}
func TestDotNetStack(t *testing.T) {
	stack := "System.InvalidOperationException: cart is closed\n" +
		"   at Acme.Shop.Cart.Add(System.String sku) in /src/Shop/Cart.cs:line 42\n" +
		"   at Acme.Shop.Repo`1.Find[T](System.Int32 id) in C:\\src\\Shop\\Repo.cs:line 7\n" +
		"   at System.Threading.Tasks.Task.Execute()\n" +
		"   at Acme.Shop.Program.Main() in /src/Shop/Program.cs:line 10"
	frames, lang := ParseFrames(stack)
	if lang != "dotnet" || len(frames) != 4 {
		t.Fatalf("lang=%q frames=%+v", lang, frames)
	}
	if frames[0].Func != "Acme.Shop.Cart.Add" || frames[0].File != "/src/Shop/Cart.cs" || frames[0].Line != 42 {
		t.Fatalf("frame0 = %+v", frames[0])
	}
	if frames[1].Func != "Acme.Shop.Repo`1.Find[T]" {
		t.Fatalf("generic frame = %+v", frames[1])
	}
	sig := Compute("cart is closed", stack, Options{})
	// The file-less System.* frame is framework, not in-app.
	if len(sig.Frames) != 3 || sig.Frames[0].File != "src/Shop/Cart.cs" {
		t.Fatalf("in-app frames = %+v", sig.Frames)
	}
	moved := "System.InvalidOperationException: cart is closed\n" +
		"   at Acme.Shop.Cart.Add(System.String sku) in /src/Shop/Cart.cs:line 99\n" +
		"   at Acme.Shop.Repo`1.Find[T](System.Int32 id) in C:\\src\\Shop\\Repo.cs:line 8\n" +
		"   at System.Threading.Tasks.Task.Execute()\n" +
		"   at Acme.Shop.Program.Main() in /src/Shop/Program.cs:line 11"
	if Compute("cart is closed", moved, Options{}).ID != sig.ID {
		t.Fatal("line numbers changed the .NET fingerprint")
	}
}

func TestRubyStack(t *testing.T) {
	stack := "/app/models/order.rb:12:in 'total'\n" +
		"/app/controllers/orders_controller.rb:8:in `create'\n" +
		"/usr/local/bundle/gems/rack-3.0/lib/rack/handler.rb:5:in 'run'\n" +
		"/app/jobs/report_job.rb:3:in 'block in perform'"
	frames, lang := ParseFrames(stack)
	if lang != "ruby" || len(frames) != 4 {
		t.Fatalf("lang=%q frames=%+v", lang, frames)
	}
	if frames[0].Func != "total" || frames[0].File != "/app/models/order.rb" || frames[0].Line != 12 {
		t.Fatalf("frame0 = %+v", frames[0])
	}
	if frames[3].Func != "block in perform" {
		t.Fatalf("block frame = %+v", frames[3])
	}
	sig := Compute("NoMethodError", stack, Options{StripPrefixes: []string{"/app/"}})
	if len(sig.Frames) != 3 || sig.Frames[0].File != "models/order.rb" {
		t.Fatalf("in-app frames = %+v", sig.Frames)
	}
	moved := "/app/models/order.rb:40:in 'total'\n" +
		"/app/controllers/orders_controller.rb:9:in `create'\n" +
		"/app/jobs/report_job.rb:4:in 'block in perform'"
	if Compute("NoMethodError", moved, Options{StripPrefixes: []string{"/app/"}}).ID != sig.ID {
		t.Fatal("line numbers changed the Ruby fingerprint")
	}
}

func TestMessageLinesAreNotFrames(t *testing.T) {
	for _, stack := range []string{
		"at home (now) we wait",
		"failed at checkout.rb for user 12",
		"see order.rb:12 for details",
	} {
		if frames, _ := ParseFrames(stack); len(frames) != 0 {
			t.Fatalf("ParseFrames(%q) = %+v, want no frames", stack, frames)
		}
	}
}
