// Package agentcatalog is the reviewed catalog of agents Vandra knows how
// to find, install and update.
package agentcatalog

import "github.com/openvandra/vandra/internal/apppb"

// Recipe is one agent of the catalog. Nothing is installed from it but on
// request; an Automatic one is added and enabled once found installed,
// unless the person removed it on this Node.
type Recipe struct {
	ID, Name string
	// Homepage is the vendor's official page.
	Homepage string
	// Plugin is the shipped agent plugin that runs it, such as "claude".
	Plugin string
	// Names are the names its programs go by on a search path.
	Names []string
	// Version is the argv, after the program, that prints its version.
	Version []string
	// Methods are the ways to install it, preferred first.
	Methods []Method
	// Automatic has the Node add and enable it once found installed, as
	// the agents Vandra ships plugins for. Other ACP agents are not.
	Automatic bool
	// LocateOnly forbids running the program to discover its version.
	LocateOnly bool
}

// Method is one way to install and update a recipe's agent.
type Method struct {
	Method apppb.InstallMethod
	// Platforms are the GOOS values it works on; none means all.
	Platforms []string
	// Package is what it installs, such as an npm package's name or a
	// Homebrew cask's; the method updates only an installation of the
	// same package, as Updatable says.
	Package string
	// Requires are programs it needs and never installs, such as "node".
	Requires []Requirement
	// Script is the https URL of the vendor's installer, for one run as a
	// file: DownloadScript fetches it, from ScriptHosts alone, into a new
	// directory, whose path "{script}" stands for. Empty for package
	// managers. Only the catalog names one.
	Script      string
	ScriptHosts []string
	// Install and Update are argv run directly, never through a shell, as
	// the Node's user, without elevation. "{package}", "{version}",
	// "{prefix}", "{script}" and "{program}" stand for those of the
	// operation, and each one named must be set. An empty Update means
	// the program updates itself with no command to ask it; one that
	// updates itself on request names "{program}".
	Install, Update []string
	// Env are variables Install and Update are given beyond the Node's
	// own, such as one that has the installer ask nothing; "NAME=value".
	Env []string
	// Registry is the npm package it installs from the npm registry the
	// user's npm uses, a mirror that may not have the release yet; empty
	// for a method that uses none.
	Registry string
	// UserPrefix is the prefix under the user's home, such as
	// "~/.local", it may install under instead of its usual place; empty
	// if it may not.
	UserPrefix string
	// PrefixArgs follow Install for an install under UserPrefix, such as
	// ["--prefix", "{prefix}"].
	PrefixArgs []string
	// VersionArgs follow Install and Update when Vars.Version is a
	// concrete release number rather than a channel name such as "latest",
	// such as ["--ref", "v{version}"].
	VersionArgs []string
	// Latest is where its newest release is published, for an
	// installation following no channel named in Channels.
	Latest Source
	// Channels are where the newest release of each release channel an
	// installation may follow is published, such as "stable"; see
	// Recipe.Channel.
	Channels map[string]Source
}

// Requirement is a program a method needs and never installs.
type Requirement struct {
	Program string
	// Min is the oldest version that will do; empty for any.
	Min string
}

// Source is an official public source of an agent's newest release,
// asked with no account, path or installed version.
type Source struct {
	Kind SourceKind
	// URL is the https URL asked. "{platform}" in it stands for the
	// vendor's name of the Node's platform in Platforms.
	URL string
	// Platforms maps "GOOS/GOARCH" to the vendor's name of the platform,
	// for a URL naming "{platform}"; a platform it lacks is unsupported.
	Platforms map[string]string
	// Channel is the dist-tag or channel read, such as "latest".
	Channel string
}

// SourceKind is how a Source publishes releases.
type SourceKind uint8

const (
	// SourceNone is no source: the newest release is not known.
	SourceNone SourceKind = iota
	// SourceNPM is an npm registry package document's dist-tags.
	SourceNPM
	// SourceHomebrew is Homebrew's formula or cask metadata.
	SourceHomebrew
	// SourceManifest is a vendor's release manifest.
	SourceManifest
)
