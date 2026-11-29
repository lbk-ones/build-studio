package desktop

import "errors"

// AutostartArgument marks an invocation from the OS login entry.
const AutostartArgument = "--autostart"

var errAutostartUnavailable = errors.New("开机自启仅适用于 Windows 发布版")
