package sqlitedb

// On Windows databases inherit access control from the private state directory.
func PrivateFile(string) error { return nil }
