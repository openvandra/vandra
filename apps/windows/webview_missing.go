package main

// webviewMissing reads the loader's lookup: it gives no version and no error
// when no runtime is installed. An error says nothing of that, and comes
// again, with its reason, once the web view starts.
func webviewMissing(version string, err error) bool { return version == "" && err == nil }
