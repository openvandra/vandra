package plugin

import (
	"slices"
	"testing"
)

func TestLocalDriverGrantsOnlyWhatThePersonPassed(t *testing.T) {
	if _, err := PlanLocal("mytool", DriverAgent, []string{"content.read"}); err == nil {
		t.Error("agent/3 took a grant")
	}
	if _, err := PlanLocal("ldap", DriverAdmission, []string{"content.read"}); err == nil {
		t.Error("admission/1 took content.read")
	}
	if _, err := PlanLocal("x", DriverEnvelope, nil); err == nil {
		t.Error("envelope/1 ran without a manifest")
	}
	if _, err := PlanLocal("manual", DriverRouter, nil); err == nil {
		t.Error("a router took the kernel's manual")
	}

	router, err := PlanLocal("cost", DriverRouter, nil)
	if err != nil {
		t.Fatal(err)
	}
	usable, err := router.CheckHandshake(Handshake{ID: "cost", Name: "Cost", Capabilities: []string{"content"}})
	if err != nil || len(usable) != 0 {
		t.Errorf("content without --grant content.read: usable %v, %v", usable, err)
	}
	if _, err := router.CheckHandshake(Handshake{ID: "other", Name: "Cost"}); err == nil {
		t.Error("a router answering another id was accepted")
	}
	if _, err := router.CheckHandshake(Handshake{ID: "cost", Name: "Cost", Capabilities: []string{"knock"}}); err == nil {
		t.Error("a capability outside the cap was accepted")
	}
	granted, _ := PlanLocal("cost", DriverRouter, []string{"content.read"})
	if usable, _ := granted.CheckHandshake(Handshake{ID: "cost", Name: "Cost", Capabilities: []string{"content"}}); !slices.Equal(usable, []string{"content"}) {
		t.Errorf("content with its grant: usable %v", usable)
	}

	ldap, _ := PlanLocal("ldap", DriverAdmission, nil)
	if !slices.Equal(ldap.Grants, []string{"admission.vouch"}) {
		t.Errorf("admission/1 created with %v", ldap.Grants)
	}
	if usable, _ := ldap.CheckHandshake(Handshake{ID: "ldap", Name: "LDAP", Capabilities: []string{"knock", "http"}}); !slices.Equal(usable, []string{"knock"}) {
		t.Errorf("http without --grant admission.http: usable %v", usable)
	}
	if usable, err := ldap.CheckHandshake(Handshake{ID: "ldap", Name: "LDAP", Capabilities: []string{"http", "knock"}}); err != nil || !slices.Equal(usable, []string{"knock"}) {
		t.Errorf("capabilities in another order: %v %v", usable, err)
	}
	if _, err := ldap.CheckHandshake(Handshake{ID: "ldap", Name: "LD\u202eAP", Capabilities: []string{"knock"}}); err == nil {
		t.Error("a name with a bidi override was accepted")
	}

	acp, _ := PlanLocal("gem", DriverACP, nil)
	if _, err := acp.CheckHandshake(Handshake{Capabilities: []string{"reattach", "usage"}}); err != nil {
		t.Errorf("ACP within the adapter's cap: %v", err)
	}
	if _, err := acp.CheckHandshake(Handshake{Capabilities: []string{"usage", "account"}}); err == nil {
		t.Error("ACP claimed a capability the adapter does not have")
	}
}
