package agentprocess

import "testing"

func TestNpmEntryPoint(t *testing.T) {
	for _, line := range []string{
		`"%_prog%" "%dp0%\node_modules\@vendor\agent\cli.js" %*`,
		`endLocal & goto #_undefined_# 2>NUL & "%_prog%" "%dp0%\node_modules\@vendor\agent\cli.js" %*`,
		`endLocal & goto #_undefined_# 2>NUL || title %COMSPEC% & "%_prog%"  "%dp0%\node_modules\@vendor\agent\cli.js" %*`,
	} {
		got, native, ok := npmTarget("@ECHO off\r\n" + line + "\r\n")
		if !ok || native || got != "node_modules/@vendor/agent/cli.js" {
			t.Fatalf("%q: %q, %v %v", line, got, native, ok)
		}
	}
	// A package that ships its own program.
	got, native, ok := npmTarget("@ECHO off\r\nCALL :find_dp0\r\n\"%dp0%\\node_modules\\@vendor\\agent\\bin\\agent.exe\"   %*\r\n")
	if !ok || !native || got != "node_modules/@vendor/agent/bin/agent.exe" {
		t.Fatalf("native: %q, %v %v", got, native, ok)
	}
}

func TestRejectUnsupportedShims(t *testing.T) {
	for _, line := range []string{
		`cmd /c agent %*`,
		`"%_prog%" "%dp0%\..\cli.js" %*`,
		`"%_prog%" "%dp0%\node_modules\..\cli.js" %*`,
		`"%_prog%" "%dp0%\node_modules\%other%\cli.js" %*`,
		`"%_prog%" "%dp0%\node_modules\agent.cmd" %*`,
		`"%_prog%" "%dp0%\node_modules\cli.js" %* & anything`,
		`"%_prog%" "%dp0%\node_modules\C:\cli.js" %*`,
		`"%dp0%\node_modules\agent\cli.js" %*`,
		`"%dp0%\..\agent.exe" %*`,
		`"%dp0%\node_modules\agent.exe" %* & anything`,
	} {
		if got, _, ok := npmTarget(line); ok {
			t.Errorf("accepted %q as %q", line, got)
		}
	}
	line := `"%_prog%" "%dp0%\node_modules\agent\cli.js" %*`
	if _, _, ok := npmTarget(line + "\n" + line); ok {
		t.Fatal("accepted ambiguous entry points")
	}
}
