package main

import "testing"

func TestOnlyAVandraLinkGoesToThePage(t *testing.T) {
	if got := openRoute("vandra://relays/relay.example/n#x=1&y=2"); got != "#/open/vandra%3A%2F%2Frelays%2Frelay.example%2Fn%23x%3D1%26y%3D2" {
		t.Fatalf("route %q", got)
	}
	for _, link := range []string{"https://relay.example", "javascript:alert(1)", "vandra"} {
		if got := openRoute(link); got != "" {
			t.Errorf("%s opened %q", link, got)
		}
	}
}

func TestANoticeOpensOnlyAConversation(t *testing.T) {
	if !isRoute("#/c/abcdefghijklmnopqrstuvwxyz") || !isRoute("#/n/0123456789ab/c/abcdefghijklmnopqrstuvwxyz") {
		t.Fatal("a conversation's route was refused")
	}
	for _, r := range []string{"#/settings", "javascript:alert(1)", "#/c/abc'); x('"} {
		if isRoute(r) {
			t.Errorf("%q passed", r)
		}
	}
}

func TestOnlyTheNodesPagesStayInTheWindow(t *testing.T) {
	node := "http://127.0.0.1:7878"
	if !sameOrigin("http://127.0.0.1:7878/#/c/x", node) || sameOrigin("http://127.0.0.1:7879/", node) ||
		sameOrigin("https://127.0.0.1:7878/", node) || sameOrigin("http://evil.example/?127.0.0.1:7878", node) {
		t.Fatal("origins told apart wrongly")
	}
	if !external("https://example.com/x") || !external("mailto:a@example.com") ||
		external("file:///C:/Windows/System32/calc.exe") || external("ms-settings:") || external("javascript:x") {
		t.Fatal("what the system may open told apart wrongly")
	}
}

func TestAppKeyIsTakenOnlyForAPlainLocalAddress(t *testing.T) {
	k, ok := parseAppKey([]byte(`{"pkcs8":"a","public":"b","network":"n","node":"d","url":"http://127.0.0.1:7878/"}`))
	if !ok || k.origin() != "http://127.0.0.1:7878" || k.device()["pkcs8"] != "a" {
		t.Fatalf("%+v %v", k, ok)
	}
	for _, s := range []string{
		`{"pkcs8":"a","public":"b","url":"https://127.0.0.1:7878/"}`,
		`{"pkcs8":"a","public":"b","url":"http://127.0.0.1:7878/#/networks/x"}`,
		`{"public":"b","url":"http://127.0.0.1:7878/"}`,
		`not json`,
	} {
		if _, ok := parseAppKey([]byte(s)); ok {
			t.Errorf("took %s", s)
		}
	}
}

func TestSetupReadsWhatJoinSays(t *testing.T) {
	if c, ok := codeIn("Asking...\nCode: 123456\n"); !ok || c != "123456" {
		t.Fatalf("code %q %v", c, ok)
	}
	const link = "https://node.example.test/auth/oidc/node?challenge=synthetic"
	if _, ok := codeIn("Sign in: " + link); ok {
		t.Fatal("partial URL became clickable")
	}
	if got, ok := codeIn("Sign in: " + link + "\n"); !ok || got != link {
		t.Fatal("missing sign-in prompt")
	}
	if joinReason("noise\nvandra: the Node refused\n") != "the Node refused" || joinReason("") != "the join failed" {
		t.Fatal("reason")
	}
	if !validName("Home") || validName("") || validName("a\nb") || validName(string(make([]byte, 65))) {
		t.Fatal("names")
	}
}

func TestDownloadsTakeOnlyTheNodePagesOwnBlobs(t *testing.T) {
	origin := "http://127.0.0.1:7878"
	if !pageBlob("blob:"+origin+"/synthetic", origin) {
		t.Fatal("refused the page's download")
	}
	for _, address := range []string{
		"blob:http://127.0.0.1:7879/synthetic",
		"blob:https://example.com/synthetic",
		"blob:null/synthetic",
		"file:///synthetic",
		origin + "/synthetic",
	} {
		if pageBlob(address, origin) {
			t.Fatalf("allowed %q", address)
		}
	}
}
