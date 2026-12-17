package main

import "github.com/godbus/dbus/v5"

// showNotification asks the desktop's notification server over D-Bus, as
// notify-send does.
func showNotification(app, title, body string) error {
	conn, err := dbus.SessionBus()
	if err != nil {
		return err
	}
	obj := conn.Object("org.freedesktop.Notifications", "/org/freedesktop/Notifications")
	// The arguments: app name, id to replace, icon, summary, body, actions,
	// hints, timeout (-1 leaves it to the server).
	return obj.Call("org.freedesktop.Notifications.Notify", 0,
		app, uint32(0), "", title, body, []string{}, map[string]dbus.Variant{}, int32(-1)).Err
}
