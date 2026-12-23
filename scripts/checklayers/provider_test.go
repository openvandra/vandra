package main

import "testing"

func TestProviderIsolation(t *testing.T) {
	for _, sub := range []string{"", "/endpoint", "/claudeaccount", "/bridge", "/internal/adapter"} {
		for _, kernel := range []string{"providersecret", "providerlease", "provideregress"} {
			if goImportAllowed(facade("provider")+sub, facade("app")+"/internal/"+kernel) {
				t.Errorf("provider%s imports %s", sub, kernel)
			}
		}
	}
}
