package agentfind

import "golang.org/x/sys/windows/registry"

// hostRegistry reads the machine's and the user's Path, unexpanded.
func hostRegistry() []regPath {
	var out []regPath
	for _, k := range []struct {
		root registry.Key
		path string
	}{
		{registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\Session Manager\Environment`},
		{registry.CURRENT_USER, `Environment`},
	} {
		key, err := registry.OpenKey(k.root, k.path, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		value, kind, err := key.GetStringValue("Path")
		_ = key.Close()
		if err == nil {
			out = append(out, regPath{value: value, expand: kind == registry.EXPAND_SZ})
		}
	}
	return out
}
