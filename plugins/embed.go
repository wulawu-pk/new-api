package plugins

import "io/fs"

// Source returns the embedded factory source for a task plugin key.
// Builtin upstream plugins are pruned; runtime plugins (e.g. supergpt-video)
// are loaded from the task_plugins table via pkg/jsplugin.
func Source(key string) (string, error) {
	return "", fs.ErrNotExist
}

// Icon returns the embedded sidecar logo for a factory plugin, if present.
func Icon(key string) (mediaType string, data []byte, ok bool) {
	return "", nil, false
}

// IconDataURI returns the embedded factory logo as a data URI, or empty string.
func IconDataURI(key string) string {
	return ""
}
