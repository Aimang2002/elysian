package systemdtest

import "time"

// Seed adds the demo units of the development instance (see the
// development guide): demo-sysd-* user units managed by
// testdata/demo/systemd-units.yaml.in, two unmanaged user units for the
// inbox, user units from outside the user unit directory (never
// discovered) and a few system units.
func (f *Fake) Seed() {
	now := time.Now()
	u := f.User
	user := func(x Unit) {
		if x.FragmentPath == "" {
			x.FragmentPath = f.UnitFile(x.Name)
		}
		u.Add(x)
	}
	user(Unit{Name: "demo-sysd-web.service", Description: "Demo web (systemd)", ActiveState: "active", UnitFileState: "enabled", Restart: "always",
		ExecStart: []string{"/home/demo/web/bin/server", "--port=8081"}, StartedAt: now.Add(-3 * time.Hour)})
	user(Unit{Name: "demo-sysd-worker.service", Description: "Demo worker (systemd)", ActiveState: "inactive", UnitFileState: "disabled", Restart: "on-failure",
		ExecStart: []string{"/usr/bin/python3", "/home/demo/worker/main.py"}})
	user(Unit{Name: "demo-sysd-failed.service", Description: "Demo job that failed", ActiveState: "failed", Result: "exit-code", ExecMainCode: 1, ExecMainCodeS: 2,
		UnitFileState: "enabled", Restart: "no", ExecStart: []string{"/home/demo/bin/sync-once"}, ExitedAt: now.Add(-20 * time.Minute)})
	user(Unit{Name: "demo-sysd-flappy.service", Description: "Demo service in a restart loop", ActiveState: "active", UnitFileState: "enabled", Restart: "always",
		NRestarts: 4, ExecStart: []string{"/home/demo/bin/flappy"}})
	u.Flap("demo-sysd-flappy.service", true)
	// Not managed: they show up in the inbox.
	user(Unit{Name: "inbox-notes.service", Description: "Notes sync", ActiveState: "active", UnitFileState: "enabled", Restart: "always",
		ExecStart: []string{"/home/demo/notes/notes-sync", "--interval=60", "--config=/home/demo/notes/config.toml"}})
	user(Unit{Name: "Inbox-Backup.service", Description: "Nightly backup", ActiveState: "inactive", UnitFileState: "disabled", Restart: "no",
		ExecStart: []string{"/home/demo/bin/backup.sh"}})
	user(Unit{Name: "inbox-tunnel@.service", Template: true})
	user(Unit{Name: "inbox-tunnel@home.service", Description: "Tunnel to home", ActiveState: "active", UnitFileState: "enabled", Restart: "always",
		ExecStart: []string{"/home/demo/bin/tunnel", "home"}})
	// Shipped with the system: never discovered.
	user(Unit{Name: "dbus.service", Description: "D-Bus User Message Bus", ActiveState: "active", UnitFileState: "static",
		FragmentPath: "/usr/lib/systemd/user/dbus.service", ExecStart: []string{"/usr/bin/dbus-daemon", "--session"}})
	user(Unit{Name: "gnome-keyring-daemon.service", Description: "GNOME Keyring", ActiveState: "inactive", UnitFileState: "disabled",
		FragmentPath: "/usr/lib/systemd/user/gnome-keyring-daemon.service"})
	if s := f.System; s != nil {
		s.Add(Unit{Name: "cron.service", Description: "Regular background program processing daemon", ActiveState: "active", UnitFileState: "enabled",
			Restart: "on-failure", FragmentPath: "/lib/systemd/system/cron.service", ExecStart: []string{"/usr/sbin/cron", "-f"}, StartedAt: now.Add(-48 * time.Hour)})
		s.Add(Unit{Name: "demo-system-nginx.service", Description: "Demo nginx (system)", ActiveState: "active", UnitFileState: "enabled", Restart: "on-failure",
			FragmentPath: "/lib/systemd/system/demo-system-nginx.service", ExecStart: []string{"/usr/sbin/nginx", "-g", "daemon on; master_process on;"}})
		// A user without the adm group cannot read the system journal.
		s.SetLogsFail("hint")
	}
	for i := 0; i < 30; i++ {
		u.Log("demo-sysd-web.service", 6, "GET /health 200")
		if i%7 == 0 {
			u.Log("demo-sysd-web.service", 3, "upstream timed out")
		}
	}
	u.Log("demo-sysd-failed.service", 3, "sync-once: cannot reach the remote (exit 2)")
}
