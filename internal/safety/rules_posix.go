package safety

import (
	"fmt"
	"strings"

	"github.com/nware49/ezsh/internal/env"
)

// posixRules handles POSIX utilities and shell builtins (bash, zsh, sh, fish,
// and native tools called from PowerShell on Linux/macOS).
func posixRules(r *rc) bool {
	c := r.c
	args := c.Args
	name := c.Name
	for _, pre := range []string{"mkfs.", "fsck.", "mkfs_", "mount."} {
		if strings.HasPrefix(name, pre) {
			name = strings.TrimSuffix(pre, ".")
			name = strings.TrimSuffix(name, "_")
		}
	}
	switch name {
	// --- wrappers -------------------------------------------------------------
	case "sudo", "doas", "pkexec", "run0", "please", "gsudo":
		inner := skipOptions(args, "u", "g", "C", "D", "h", "p", "r", "t", "T", "U", "-user", "-group")
		if len(inner) == 0 || exactArg(args, "-i", "-s", "--login", "--shell") && len(positionals(inner)) == 0 {
			r.add("privilege.shell", High, "opens a root (administrator) shell")
			return true
		}
		if exactArg(args, "-l", "-v", "-k", "-K", "--list", "--validate") && len(positionals(args)) == 0 {
			return r.readOnly()
		}
		r.add("privilege.escalation", High, "runs with administrator (root) privileges")
		r.inner(inner, nil)
		return true
	case "su":
		if s, ok := valueAfter(args, "-c", "--command"); ok {
			r.add("privilege.escalation", High, "runs with another user's privileges")
			r.a.nested(s, env.FamilyPOSIX, 0)
			return true
		}
		r.add("privilege.shell", High, "switches to another user (usually root)")
		return true
	case "env":
		inner := skipEnvArgs(args)
		if len(inner) == 0 {
			r.add("credentials.env", Medium, "prints all environment variables, which may include secrets")
			return true
		}
		return r.inner(inner, nil)
	case "nice", "nohup", "time", "stdbuf", "ionice", "unbuffer", "caffeinate", "command", "builtin", "exec", "taskset", "chrt", "strace", "ltrace", "torsocks", "proxychains", "proxychains4", "firejail", "systemd-run", "script":
		if c.Name == "command" && exactArg(args, "-v", "-V") {
			return r.readOnly()
		}
		if c.Name == "exec" {
			r.a.session = true
		}
		inner := skipOptions(args, "n", "c", "p", "i", "o", "e", "s", "u", "-adjustment")
		if c.Name == "taskset" || c.Name == "chrt" {
			if len(inner) > 0 {
				inner = inner[1:]
			}
		}
		if c.Name == "script" {
			if s, ok := valueAfter(args, "-c", "--command"); ok {
				r.a.nested(s, env.FamilyPOSIX, 0)
				r.add("modifies", Medium, "records a terminal session to a file")
				return true
			}
		}
		if len(inner) == 0 {
			return c.Name == "command" || c.Name == "builtin" || c.Name == "time"
		}
		return r.inner(inner, nil)
	case "timeout":
		inner := skipOptions(args, "s", "k", "-signal", "-kill-after")
		if len(inner) > 1 {
			return r.inner(inner[1:], nil) // first positional is the duration
		}
		return false
	case "watch":
		inner := skipOptions(args, "n", "d", "g", "e", "t", "x", "-interval")
		if len(inner) == 0 {
			return false
		}
		if exactArg(args, "-x", "--exec") {
			return r.inner(inner, nil)
		}
		r.a.nested(strings.Join(inner, " "), env.FamilyPOSIX, 0)
		return r.readOnly()
	case "xargs":
		inner := skipOptions(args, "n", "I", "i", "P", "L", "l", "d", "a", "E", "e", "s", "-max-args", "-replace", "-max-procs", "-delimiter", "-arg-file")
		if len(inner) == 0 {
			return r.readOnly() // defaults to echo
		}
		ic := *c
		ic.FromStdin = true
		r.c = &ic
		return r.inner(inner, nil)
	case "flock":
		if s, ok := valueAfter(args, "-c", "--command"); ok {
			r.a.nested(s, env.FamilyPOSIX, 0)
			return true
		}
		p := positionals(args)
		if len(p) > 1 {
			return r.inner(p[1:], nil)
		}
		return false
	case "chroot":
		r.add("privilege.chroot", High, "changes the root directory (requires root)")
		if p := positionals(args); len(p) > 1 {
			r.inner(p[1:], nil)
		}
		return true

	// --- shells and interpreters -------------------------------------------------
	case "sh", "bash", "zsh", "dash", "ksh", "ash", "mksh", "fish", "csh", "tcsh", "busybox":
		if c.Name == "busybox" {
			if len(args) > 0 {
				return r.inner(args, nil)
			}
			return false
		}
		if s, ok := valueAfter(args, "-c"); ok || shortFlag(args, "c") {
			if !ok {
				// -lc 'cmd' style cluster
				for i, a := range args {
					if strings.HasPrefix(a, "-") && strings.Contains(a, "c") && i+1 < len(args) {
						s = args[i+1]
						break
					}
				}
			}
			fam := env.FamilyPOSIX
			if c.Name == "fish" {
				fam = env.FamilyFish
			}
			if containsDynamic(c, s) {
				r.add("dynamic.code", High, "runs shell code that is computed at runtime")
				return true
			}
			r.a.nested(s, fam, 0)
			r.ro = true
			r.added = true
			return true
		}
		if p := positionals(args); len(p) > 0 {
			r.add("script.run", Medium, fmt.Sprintf("runs the script %s", p[0]))
			return true
		}
		if r.stage > 0 {
			r.added = true // reads code from stdin: the pipeline rules explain the risk
			return true
		}
		r.add("shell.interactive", Medium, "starts a new shell")
		return true
	case "eval":
		code := strings.Join(args, " ")
		if dynamicAny(c) {
			r.add("dynamic.code", High, "evaluates code that is computed at runtime, so ezsh cannot see what it runs")
			return true
		}
		r.a.nested(code, env.FamilyPOSIX, 0)
		r.ro, r.added = true, true
		return true
	case "source", ".":
		r.a.session = true
		r.add("script.source", Medium, "runs a script inside the current shell")
		return true
	case "python", "python2", "python3", "py", "perl", "ruby", "node", "nodejs", "php", "lua", "deno", "bun", "Rscript", "rscript", "osascript", "pwsh", "powershell":
		return interpreterRule(r)
	case "ssh":
		r.add("network.ssh", Medium, "connects to a remote machine")
		if p := positionals(args); len(p) > 1 {
			r.a.nested(strings.Join(p[1:], " "), env.FamilyPOSIX, 0)
		}
		return true
	case "cmd":
		return cmdExeRule(r)

	// --- deletion -----------------------------------------------------------------
	case "rm", "unlink", "rmdir", "srm", "trash", "trash-put", "gio":
		return rmRule(r)
	case "shred", "wipe":
		for _, p := range positionals(args) {
			if classifyDeletePath(p, r.a.ctx) == pathDevice {
				r.add("disk.wipe", Critical, "irreversibly wipes a disk device")
				return true
			}
		}
		r.add("delete.shred", High, "irreversibly overwrites and destroys files")
		return true
	case "find":
		return findRule(r)
	case "truncate":
		r.add("modifies.truncate", Medium, "truncates or resizes files")
		return true

	// --- disks and filesystems ------------------------------------------------------
	case "dd":
		for _, a := range args {
			if strings.HasPrefix(a, "of=") {
				t := strings.TrimPrefix(a, "of=")
				if classifyWritePath(t, r.a.ctx) == pathDevice {
					r.add("disk.dd", Critical, "writes raw data onto a disk device, destroying its contents")
					return true
				}
				r.add("disk.dd.file", High, "low-level copy that overwrites "+t)
				return true
			}
		}
		r.add("disk.dd.read", Medium, "low-level data copy")
		return true
	case "mkfs", "mke2fs", "mkswap", "mkdosfs", "newfs", "wipefs", "blkdiscard", "badblocks", "zpool", "zfs", "lvremove", "vgremove", "pvremove", "mdadm", "cryptsetup":
		switch {
		case c.Name == "badblocks" && !flag(args, "wn", "non-destructive"):
			return r.readOnly()
		case c.Name == "zpool" && firstPositional(args) != "destroy" && firstPositional(args) != "labelclear":
			if sub := firstPositional(args); sub == "list" || sub == "status" || sub == "iostat" || sub == "get" {
				return r.readOnly()
			}
			return r.medium("disk.zfs", "changes ZFS pools")
		case c.Name == "zfs" && firstPositional(args) != "destroy":
			if sub := firstPositional(args); sub == "list" || sub == "get" {
				return r.readOnly()
			}
			return r.medium("disk.zfs", "changes ZFS datasets")
		case c.Name == "cryptsetup" && !strings.Contains(strings.Join(args, " "), "luksFormat") && !strings.Contains(strings.Join(args, " "), "erase"):
			if exactArg(args, "status", "luksDump", "isLuks") {
				return r.readOnly()
			}
			r.add("disk.crypt", High, "changes encrypted volumes")
			return true
		case c.Name == "mdadm" && flag(args, "D", "detail", "examine", "query"):
			return r.readOnly()
		}
		r.add("disk.format", Critical, "formats or erases a disk, partition or volume")
		return true
	case "fdisk", "sfdisk", "cfdisk", "gdisk", "sgdisk", "parted", "gparted":
		if flag(args, "l", "list") || exactArg(args, "print") && c.Name == "parted" {
			return r.readOnly()
		}
		r.add("disk.partition", Critical, "modifies disk partitions")
		return true
	case "diskutil":
		sub := strings.ToLower(firstPositional(args))
		switch {
		case sub == "list" || sub == "info" || sub == "activity" || strings.HasPrefix(sub, "list"):
			return r.readOnly()
		case strings.Contains(sub, "erase") || strings.Contains(sub, "partition") || strings.Contains(sub, "zero") || sub == "secureerase" || sub == "reformat":
			r.add("disk.format", Critical, "erases or repartitions a disk")
		default:
			r.add("disk.diskutil", High, "changes disks or volumes")
		}
		return true
	case "mount", "umount":
		if len(args) == 0 || exactArg(args, "-l") && c.Name == "mount" {
			return r.readOnly()
		}
		r.add("system.mount", High, "mounts or unmounts filesystems")
		return true
	case "swapon", "swapoff", "fsck", "e2fsck", "tune2fs", "resize2fs", "losetup", "hdparm", "nvme":
		if (c.Name == "swapon" && flag(args, "s", "show", "summary")) || c.Name == "losetup" && len(args) == 0 ||
			c.Name == "nvme" && exactArg(args, "list", "smart-log", "id-ctrl") {
			return r.readOnly()
		}
		if c.Name == "hdparm" && (strings.Contains(strings.Join(args, " "), "--security-erase") || strings.Contains(strings.Join(args, " "), "--trim-sector")) ||
			c.Name == "nvme" && exactArg(args, "format", "sanitize") {
			r.add("disk.format", Critical, "erases a disk")
			return true
		}
		r.add("system.disk", High, "changes disk or filesystem settings")
		return true

	// --- permissions & ownership -------------------------------------------------------
	case "chmod", "chown", "chgrp", "chattr", "setfacl", "chflags":
		return permRule(r)

	// --- processes & power ---------------------------------------------------------------
	case "kill":
		for _, p := range positionals(args) {
			if p == "1" || p == "-1" {
				r.add("process.killall", Critical, "kills init or every process you own")
				return true
			}
		}
		if exactArg(args, "-1") && len(positionals(args)) == 0 {
			r.add("process.killall", Critical, "kills every process you are allowed to kill")
			return true
		}
		if exactArg(args, "-l", "-L") {
			return r.readOnly()
		}
		r.add("process.kill", Medium, "stops a running process")
		return true
	case "pkill", "killall", "killall5", "skill", "fuser", "xkill":
		if c.Name == "fuser" && !flag(args, "k", "kill") {
			return r.readOnly()
		}
		if c.Name == "killall5" || exactArg(args, "-u") && containsAny(positionals(args), "root") {
			r.add("process.killall", Critical, "kills system processes")
			return true
		}
		for _, p := range positionals(args) {
			if criticalProcess(p) {
				r.add("process.critical", High, "stops a critical system process ("+p+")")
				return true
			}
		}
		r.add("process.kill", Medium, "stops running processes by name")
		return true
	case "shutdown", "reboot", "halt", "poweroff", "init", "telinit":
		if c.Name == "shutdown" && exactArg(args, "-c") {
			return r.readOnly()
		}
		if (c.Name == "init" || c.Name == "telinit") && len(args) == 0 {
			return false
		}
		r.add("system.power", High, "shuts down or restarts the machine")
		return true
	case "systemctl":
		return systemctlRule(r)
	case "service":
		if exactArg(args, "--status-all") || len(args) >= 2 && args[1] == "status" {
			return r.readOnly()
		}
		if len(args) >= 2 && (args[1] == "stop" || args[1] == "disable") {
			r.add("system.service", High, "stops a system service")
			return true
		}
		r.add("system.service", Medium, "changes a system service")
		return true
	case "launchctl":
		sub := firstPositional(args)
		switch sub {
		case "list", "print", "print-disabled", "blame", "dumpstate", "managerpid", "getenv", "version", "procinfo", "hostinfo":
			return r.readOnly()
		case "unload", "bootout", "disable", "remove", "kill", "reboot", "stop":
			r.add("system.service", High, "stops or removes a launchd service")
		default:
			r.add("system.service", Medium, "changes a launchd service")
		}
		return true
	case "crontab":
		switch {
		case exactArg(args, "-l"):
			return r.readOnly()
		case exactArg(args, "-r"):
			r.add("system.cron", High, "deletes all your scheduled cron jobs")
		default:
			r.add("system.cron", Medium, "changes scheduled cron jobs")
		}
		return true
	case "at", "batch", "atrm":
		r.add("system.cron", Medium, "schedules or removes jobs")
		return true

	// --- system configuration -------------------------------------------------------------
	case "sysctl":
		if flag(args, "w", "write", "system", "load") || argPrefix(positionals(args), "") && strings.Contains(strings.Join(args, " "), "=") {
			r.add("system.kernel", High, "changes kernel parameters")
			return true
		}
		return r.readOnly()
	case "iptables", "ip6tables", "nft", "ufw", "firewall-cmd", "pfctl", "iptables-restore", "ebtables":
		joined := strings.Join(args, " ")
		if c.Name == "ufw" && (firstPositional(args) == "status" || firstPositional(args) == "show") ||
			(c.Name == "iptables" || c.Name == "ip6tables") && flag(args, "LS", "list", "list-rules") && !flag(args, "FADIX", "flush", "delete", "append", "insert") ||
			c.Name == "nft" && strings.HasPrefix(joined, "list") ||
			c.Name == "firewall-cmd" && (strings.Contains(joined, "--list") || strings.Contains(joined, "--get") || strings.Contains(joined, "--state") || strings.Contains(joined, "--query")) {
			return r.readOnly()
		}
		if c.Name == "ufw" && firstPositional(args) == "disable" || flag(args, "F", "flush") || c.Name == "pfctl" && exactArg(args, "-d") {
			r.add("security.firewall", Critical, "disables or flushes the firewall")
			return true
		}
		r.add("security.firewall", High, "changes firewall rules")
		return true
	case "setenforce":
		if exactArg(args, "0", "Permissive", "permissive") {
			r.add("security.selinux", Critical, "disables SELinux enforcement")
			return true
		}
		r.add("security.selinux", High, "changes SELinux mode")
		return true
	case "csrutil", "spctl":
		if exactArg(args, "status", "--status", "--assess", "-a") {
			return r.readOnly()
		}
		if exactArg(args, "disable", "--master-disable", "--global-disable") {
			r.add("security.macos", Critical, "disables a macOS security protection")
			return true
		}
		r.add("security.macos", High, "changes macOS security settings")
		return true
	case "ip":
		sub := firstPositional(args)
		joined := " " + strings.Join(args, " ") + " "
		if strings.Contains(joined, " add ") || strings.Contains(joined, " del ") || strings.Contains(joined, " delete ") ||
			strings.Contains(joined, " set ") || strings.Contains(joined, " flush ") || strings.Contains(joined, " change ") || strings.Contains(joined, " replace ") {
			r.add("network.config", High, "changes network configuration")
			return true
		}
		_ = sub
		return r.readOnly()
	case "ifconfig", "route", "arp", "networksetup", "nmcli", "netplan", "resolvectl", "scutil":
		if len(args) == 0 || exactArg(args, "-a", "-n", "-an", "-l", "-s", "show", "status", "list", "--dns", "--nwi", "-listallnetworkservices", "-getinfo") ||
			c.Name == "nmcli" && (firstPositional(args) == "device" || firstPositional(args) == "connection" || firstPositional(args) == "general") && !containsAny(args, "up", "down", "delete", "modify", "add", "connect", "disconnect") ||
			c.Name == "networksetup" && argPrefix(args, "-get", "-list") {
			return r.readOnly()
		}
		r.add("network.config", High, "changes network configuration")
		return true
	case "hostname", "hostnamectl", "timedatectl", "localectl", "date":
		switch {
		case c.Name == "date" && !flag(args, "s", "set") && !(len(positionals(args)) > 0 && !strings.HasPrefix(firstPositional(args), "+")):
			return r.readOnly()
		case c.Name == "hostname" && len(positionals(args)) == 0:
			return r.readOnly()
		case (c.Name == "hostnamectl" || c.Name == "timedatectl" || c.Name == "localectl") && (len(args) == 0 || firstPositional(args) == "status" || strings.HasPrefix(firstPositional(args), "list") || firstPositional(args) == "show"):
			return r.readOnly()
		}
		r.add("system.config", High, "changes system identity, time or locale settings")
		return true
	case "useradd", "userdel", "usermod", "adduser", "deluser", "groupadd", "groupdel", "groupmod", "passwd", "chpasswd", "visudo", "vipw", "dscl", "sysadminctl", "gpasswd", "newusers", "chsh":
		if c.Name == "passwd" && exactArg(args, "-S", "--status") || c.Name == "dscl" && containsAny(args, "-read", "-list", "-search") {
			return r.readOnly()
		}
		r.add("system.users", High, "changes user accounts, groups or passwords")
		return true
	case "modprobe", "insmod", "rmmod", "kextload", "kextunload", "update-grub", "grub-install", "grub2-install", "efibootmgr", "bootctl", "update-initramfs", "dracut", "mkinitcpio", "nvram", "bless":
		if c.Name == "efibootmgr" && len(args) == 0 || c.Name == "bootctl" && (len(args) == 0 || firstPositional(args) == "status" || firstPositional(args) == "list") ||
			c.Name == "nvram" && (exactArg(args, "-p") || len(args) == 1 && !strings.Contains(args[0], "=")) {
			return r.readOnly()
		}
		r.add("system.boot", High, "changes kernel modules or boot configuration")
		return true
	case "defaults":
		sub := firstPositional(args)
		if sub == "read" || sub == "read-type" || sub == "domains" || sub == "find" || sub == "export" && false {
			return r.readOnly()
		}
		return r.medium("system.defaults", "changes macOS preferences")
	case "security":
		sub := firstPositional(args)
		switch {
		case strings.HasPrefix(sub, "find-") && (exactArg(args, "-w", "-g")):
			r.add("credentials.keychain", High, "prints a password from the keychain")
		case sub == "dump-keychain" || sub == "export":
			r.add("credentials.keychain", High, "exports keychain contents")
		case strings.HasPrefix(sub, "find-") || strings.HasPrefix(sub, "list-") || sub == "show-keychain-info":
			return r.readOnly()
		case strings.HasPrefix(sub, "delete-"):
			r.add("credentials.keychain", High, "deletes keychain items")
		default:
			r.add("credentials.keychain", Medium, "changes keychain contents")
		}
		return true
	case "nc", "ncat", "netcat", "socat":
		if flag(args, "ec", "exec", "sh-exec", "lua-exec") || c.Name == "socat" && strings.Contains(strings.ToLower(strings.Join(args, " ")), "exec:") {
			r.add("network.shell", Critical, "exposes a shell over the network (remote access)")
			return true
		}
		if flag(args, "l", "listen") {
			r.add("network.listen", Medium, "listens for network connections")
			return true
		}
		return r.medium("network.connect", "opens a network connection")
	case "history":
		if flag(args, "cdwrp", "clear") || exactArg(args, "-c", "clear") {
			return r.medium("modifies.history", "clears or edits shell history")
		}
		return r.readOnly()
	case "export", "unset", "alias", "unalias", "set", "shopt", "setopt", "unsetopt", "declare", "typeset", "local", "readonly", "ulimit", "umask", "trap", "hash", "cd", "pushd", "popd", "builtin cd", "autoload", "zmodload", "emulate", "bindkey", "complete", "abbr", "functions", "fish_add_path", "funcsave", "bind":
		return sessionBuiltin(r)
	case "tee":
		for _, p := range positionals(args) {
			if !isNullDevice(strings.ToLower(p)) {
				switch classifyWritePath(p, r.a.ctx) {
				case pathDevice, pathCriticalFile:
					r.add("redirect.critical", Critical, "overwrites a critical system file or device")
				case pathSystem, pathSecurity:
					r.add("redirect.system", High, "writes to a system configuration location")
				default:
					r.add("modifies.write", Medium, "writes to "+p)
				}
			}
		}
		if !r.added {
			return r.readOnly()
		}
		return true
	case "cp", "mv", "install", "ln", "rsync", "scp", "sftp":
		return copyMoveRule(r)
	case "mkdir", "touch", "mktemp", "mkfifo", "split", "csplit", "patch":
		if c.Name == "mktemp" && exactArg(args, "-u", "--dry-run") {
			return r.readOnly()
		}
		return r.medium("modifies.create", "creates files or directories")
	case "sed", "perl -i":
		if flag(args, "i", "in-place") {
			for _, p := range positionals(args)[1:] {
				if c := classifyWritePath(p, r.a.ctx); c == pathSystem || c == pathCriticalFile || c == pathSecurity {
					r.add("modifies.system", High, "edits system configuration files in place")
					return true
				}
			}
			return r.medium("modifies.inplace", "edits files in place")
		}
		if script := firstPositional(args); strings.Contains(script, "w ") || strings.HasSuffix(script, "e") && strings.Contains(script, "/e") {
			return r.medium("modifies.sedwrite", "sed script writes files or runs commands")
		}
		return r.readOnly()
	case "awk", "gawk", "mawk", "nawk":
		script := firstPositional(args)
		if strings.Contains(script, "system(") || strings.Contains(script, "| \"") || strings.Contains(script, "|getline") || regexpAwkWrite(script) {
			return r.medium("modifies.awk", "awk program runs commands or writes files")
		}
		if exactArg(args, "-i") && containsAny(args, "inplace") {
			return r.medium("modifies.inplace", "edits files in place")
		}
		return r.readOnly()
	case "sort":
		if flag(args, "o", "output") {
			return r.medium("modifies.write", "writes sorted output to a file")
		}
		return r.readOnly()
	case "uniq":
		if len(positionals(args)) > 1 {
			return r.medium("modifies.write", "writes output to a file")
		}
		return r.readOnly()
	case "tar", "unzip", "gzip", "gunzip", "bzip2", "xz", "zstd", "zip", "7z", "7za", "unrar", "ar", "cpio":
		joined := strings.Join(args, " ")
		if c.Name == "tar" && (flag(args, "t", "list") || strings.HasPrefix(firstPositional(args), "t") && !strings.HasPrefix(joined, "-")) ||
			c.Name == "unzip" && flag(args, "lvZ", "") || (c.Name == "7z" || c.Name == "7za") && firstPositional(args) == "l" ||
			c.Name == "unrar" && firstPositional(args) == "l" || (c.Name == "gzip" || c.Name == "xz" || c.Name == "zstd" || c.Name == "bzip2") && flag(args, "lt", "list", "test") {
			return r.readOnly()
		}
		if c.Name == "tar" && containsAny(args, "-C", "--directory") {
			if dir, ok := valueAfter(args, "-C", "--directory"); ok {
				if cls := classifyDeletePath(dir, r.a.ctx); cls == pathRoot || cls == pathSystem {
					r.add("modifies.extract.system", High, "extracts files into a system directory")
					return true
				}
			}
		}
		return r.medium("modifies.archive", "creates or extracts archives")
	case "open", "xdg-open", "start", "gio-open", "wslview", "explorer.exe":
		return r.medium("app.open", "opens a file or application")
	case "curl":
		return curlRule(r)
	case "wget":
		joined := strings.Join(args, " ")
		if strings.Contains(joined, "-O -") || strings.Contains(joined, "-O-") || strings.Contains(joined, "-qO-") || strings.Contains(joined, "--output-document=-") || exactArg(args, "--spider") {
			return r.readOnly()
		}
		return r.medium("network.download", "downloads files")
	}
	if check, ok := posixReadOnly[c.Name]; ok {
		if check == nil || check(args) {
			return r.readOnly()
		}
		return r.medium("modifies", fmt.Sprintf("`%s` with these options changes state", c.Raw))
	}
	return false
}

func regexpAwkWrite(script string) bool {
	return strings.Contains(script, "> \"") || strings.Contains(script, ">\"") || strings.Contains(script, ">> \"")
}

// interpreterRule handles python/node/perl/... including -c/-e inline code.
func interpreterRule(r *rc) bool {
	c, args := r.c, r.c.Args
	if c.Name == "pwsh" || c.Name == "powershell" {
		return powershellExeRule(r)
	}
	inlineFlags := []string{"-c", "-e", "-r", "--eval", "-E", "--command"}
	if code, ok := valueAfter(args, inlineFlags...); ok {
		lc := strings.ToLower(code)
		for _, danger := range []string{"rmtree", "os.remove", "os.unlink", "unlink(", "rm -rf", "os.system", "subprocess", "exec(", "eval(", "child_process", "fs.rm", "rimraf", "system(", "`", "shutil.move", "requests.post", "urllib", "socket", "format(", "drop table"} {
			if strings.Contains(lc, danger) {
				r.add("code.inline.danger", High, "runs inline code that can delete files, run commands or send data")
				return true
			}
		}
		return r.medium("code.inline", "runs inline "+c.Name+" code")
	}
	if mod, ok := valueAfter(args, "-m"); ok {
		switch mod {
		case "json.tool", "pydoc", "site", "platform", "this", "timeit", "sysconfig", "pip list", "calendar":
			return r.readOnly()
		case "http.server", "SimpleHTTPServer":
			r.add("network.server", Medium, "starts a web server that shares the current directory")
			return true
		case "pip":
			ic := append([]string{"pip"}, args[indexOf(args, "pip")+1:]...)
			return r.inner(ic, nil)
		case "venv", "virtualenv":
			return r.medium("modifies.create", "creates a virtual environment")
		}
		return r.medium("script.run", "runs the Python module "+mod)
	}
	if p := positionals(args); len(p) > 0 {
		return r.medium("script.run", "runs the script "+p[0])
	}
	if r.stage > 0 {
		r.added = true // reading code from stdin: pipeline rules decide
		return true
	}
	return r.medium("shell.interactive", "starts an interactive interpreter")
}

func indexOf(args []string, s string) int {
	for i, a := range args {
		if a == s {
			return i
		}
	}
	return len(args) - 1
}

func rmRule(r *rc) bool {
	c, args := r.c, r.c.Args
	if c.Name == "gio" && firstPositional(args) != "trash" && firstPositional(args) != "remove" {
		return false
	}
	recursive := flag(args, "rR", "recursive") || c.Name == "rmdir" && flag(args, "p", "parents")
	force := flag(args, "f", "force")
	if longFlag(args, "no-preserve-root") {
		r.add("delete.root", Critical, "deletes everything on the system (--no-preserve-root)")
		return true
	}
	targets := positionals(args)
	if c.FromStdin {
		if recursive {
			r.add("delete.recursive", High, "recursively deletes paths read from input")
		} else {
			r.add("delete.files", Medium, "deletes files read from input")
		}
		return true
	}
	worst := pathOrdinary
	worstTarget := ""
	for i, t := range targets {
		cls := classifyDeletePath(t, r.a.ctx)
		if len(c.DynArgs) == len(args) {
			// mark dynamic targets
			_ = i
		}
		if severity(cls) > severity(worst) {
			worst, worstTarget = cls, t
		}
	}
	switch {
	case worst == pathRoot || worst == pathDevice:
		r.add("delete.root", Critical, "deletes the root of a filesystem or drive ("+worstTarget+")")
	case worst == pathHome && (recursive || strings.HasSuffix(worstTarget, "*")):
		r.add("delete.home", Critical, "deletes your entire home directory ("+worstTarget+")")
	case worst == pathSystem && recursive:
		r.add("delete.system", Critical, "recursively deletes a system directory ("+worstTarget+")")
	case worst == pathSystem:
		r.add("delete.system", High, "deletes system files ("+worstTarget+")")
	case worst == pathDynamic && recursive:
		r.add("delete.dynamic", High, "recursively deletes a path built from a variable ("+worstTarget+"); if the variable is empty this can hit the wrong directory")
	case worst == pathCwdWide && recursive:
		r.add("delete.cwd", High, "recursively deletes everything in the current directory")
	case recursive && force:
		r.add("delete.recursive", High, "recursively and forcibly deletes files (no undo)")
	case recursive:
		r.add("delete.recursive", High, "recursively deletes directories (no undo)")
	case worst == pathCwdWide:
		r.add("delete.cwd", High, "deletes all files in the current directory")
	default:
		r.add("delete.files", Medium, "deletes files (no undo)")
	}
	return true
}

func severity(c pathClass) int {
	switch c {
	case pathRoot, pathDevice:
		return 5
	case pathHome:
		return 4
	case pathSystem:
		return 3
	case pathDynamic:
		return 2
	case pathCwdWide:
		return 1
	}
	return 0
}

func findRule(r *rc) bool {
	args := r.c.Args
	execIdx := -1
	for i, a := range args {
		switch a {
		case "-delete":
			targets := []string{}
			for _, x := range args[:i] {
				if !strings.HasPrefix(x, "-") {
					targets = append(targets, x)
				}
			}
			for _, t := range targets {
				if cls := classifyDeletePath(t, r.a.ctx); cls == pathRoot || cls == pathHome || cls == pathSystem {
					r.add("delete.find.system", Critical, "deletes matching files under "+t)
					return true
				}
			}
			r.add("delete.find", High, "deletes every matching file (find -delete)")
			return true
		case "-exec", "-execdir", "-ok", "-okdir":
			execIdx = i
		case "-fprint", "-fprintf", "-fls", "-fprint0":
			r.add("modifies.write", Medium, "writes results to a file")
		}
		if execIdx >= 0 {
			break
		}
	}
	if execIdx >= 0 && execIdx+1 < len(args) {
		var inner []string
		for _, a := range args[execIdx+1:] {
			if a == ";" || a == `\;` || a == "+" {
				break
			}
			inner = append(inner, a)
		}
		ic := *r.c
		ic.FromStdin = true
		r.c = &ic
		return r.inner(inner, nil)
	}
	if r.added {
		return true
	}
	return r.readOnly()
}

func permRule(r *rc) bool {
	c, args := r.c, r.c.Args
	recursive := flag(args, "R", "recursive")
	if c.Name == "chflags" || c.Name == "chattr" {
		recursive = recursive || flag(args, "R", "")
	}
	pos := positionals(args)
	targets := pos
	if len(pos) > 0 && c.Name != "setfacl" {
		targets = pos[1:] // first positional is the mode/owner
	}
	worst := pathOrdinary
	wt := ""
	for _, t := range targets {
		if cls := classifyDeletePath(t, r.a.ctx); severity(cls) > severity(worst) {
			worst, wt = cls, t
		}
	}
	mode := ""
	if len(pos) > 0 {
		mode = pos[0]
	}
	switch {
	case c.Name == "chmod" && recursive && (strings.Contains(mode, "777") || mode == "a+rwx" || strings.HasSuffix(mode, "o+w") || mode == "a+w"):
		r.add("perm.world", Critical, "recursively makes files writable and executable by every user")
	case (worst == pathRoot || worst == pathSystem || worst == pathHome) && recursive:
		r.add("perm.system", Critical, "recursively changes permissions/ownership of "+wt+" (can break the system or expose files)")
	case worst == pathRoot || worst == pathSystem:
		r.add("perm.system", High, "changes permissions/ownership of system files ("+wt+")")
	case c.Name == "chmod" && (strings.Contains(mode, "777") || strings.Contains(mode, "666") || mode == "a+rwx" || mode == "o+w" || mode == "a+w" || strings.HasSuffix(mode, "o+rwx")):
		r.add("perm.world", High, "makes files writable by every user")
	case c.Name == "chmod" && (strings.Contains(mode, "u+s") || strings.Contains(mode, "g+s") || strings.HasPrefix(mode, "4") && len(mode) == 4):
		r.add("perm.setuid", High, "sets the setuid/setgid bit")
	case c.Name == "chattr" || c.Name == "chflags":
		r.add("perm.attr", High, "changes file attributes (e.g. immutable)")
	case recursive:
		r.add("perm.recursive", High, "recursively changes permissions or ownership")
	default:
		r.add("perm.change", Medium, "changes file permissions or ownership")
	}
	return true
}

func systemctlRule(r *rc) bool {
	args := r.c.Args
	sub := firstPositional(args)
	user := exactArg(args, "--user")
	switch sub {
	case "", "status", "show", "cat", "is-active", "is-enabled", "is-failed", "is-system-running", "list-units", "list-unit-files",
		"list-timers", "list-sockets", "list-dependencies", "list-jobs", "list-machines", "get-default", "help", "show-environment", "--version":
		return r.readOnly()
	case "poweroff", "reboot", "halt", "kexec", "suspend", "hibernate", "hybrid-sleep", "emergency", "rescue", "isolate", "soft-reboot":
		r.add("system.power", High, "changes the system power state or target")
	case "stop", "disable", "mask", "kill", "reset-failed":
		if user {
			r.add("system.service", Medium, "stops or disables a user service")
		} else {
			r.add("system.service", High, "stops or disables a system service")
		}
	case "set-default", "set-property", "edit", "revert", "preset", "preset-all", "set-environment", "unset-environment":
		r.add("system.service", High, "changes system service configuration")
	default:
		r.add("system.service", Medium, "starts, restarts or reloads services")
	}
	return true
}

func copyMoveRule(r *rc) bool {
	c, args := r.c, r.c.Args
	pos := positionals(args)
	if c.Name == "rsync" && longFlag(args, "delete", "delete-before", "delete-after", "delete-during", "delete-excluded", "remove-source-files") {
		r.add("delete.rsync", High, "deletes files at the destination that are missing from the source")
		return true
	}
	if c.Name == "rsync" && flag(args, "n", "dry-run") || c.Name == "rsync" && len(pos) == 1 {
		return r.readOnly()
	}
	if len(pos) == 0 {
		return r.medium("modifies.copy", "copies or moves files")
	}
	dest := pos[len(pos)-1]
	switch classifyWritePath(dest, r.a.ctx) {
	case pathDevice:
		r.add("disk.write", Critical, "writes onto a disk device")
		return true
	case pathCriticalFile:
		r.add("modifies.critical", Critical, "overwrites a critical system file ("+dest+")")
		return true
	case pathSystem, pathSecurity:
		r.add("modifies.system", High, "writes into a system location ("+dest+")")
		return true
	}
	if c.Name == "mv" && dest == "/dev/null" {
		r.add("delete.devnull", High, "moves files to /dev/null, destroying them")
		return true
	}
	switch c.Name {
	case "mv":
		for _, src := range pos[:len(pos)-1] {
			if cls := classifyDeletePath(src, r.a.ctx); cls == pathSystem || cls == pathRoot || cls == pathHome {
				r.add("modifies.system", High, "moves a system or home directory ("+src+")")
				return true
			}
		}
		r.add("modifies.move", Medium, "moves or renames files (may overwrite existing files)")
	case "ln":
		r.add("modifies.link", Medium, "creates links")
	case "scp", "sftp", "rsync":
		r.add("network.copy", Medium, "copies files to or from another machine")
	default:
		r.add("modifies.copy", Medium, "copies files (may overwrite existing files)")
	}
	return true
}

func curlRule(r *rc) bool {
	args := r.c.Args
	writes := flag(args, "oO", "output", "remote-name", "remote-name-all", "output-dir")
	sends := flag(args, "dFT", "data", "data-raw", "data-binary", "data-urlencode", "form", "upload-file", "json")
	method, hasMethod := valueAfter(args, "-X", "--request")
	if flag(args, "k", "insecure") {
		r.add("network.insecure", Medium, "disables TLS certificate checks")
	}
	switch {
	case hasMethod && strings.EqualFold(method, "DELETE"):
		r.add("network.delete", High, "sends a DELETE request")
	case sends || hasMethod && !strings.EqualFold(method, "GET") && !strings.EqualFold(method, "HEAD"):
		r.add("network.send", Medium, "sends data to a server")
	case writes:
		r.add("network.download", Medium, "downloads to a file")
	}
	if r.added {
		return true
	}
	return r.readOnly()
}

func sessionBuiltin(r *rc) bool {
	c, args := r.c, r.c.Args
	switch c.Name {
	case "cd", "pushd", "popd", "builtin cd":
		r.a.session = true
		return r.readOnly()
	case "set":
		if len(args) == 0 {
			r.add("credentials.env", Medium, "prints all shell variables, which may include secrets")
			return true
		}
		r.a.session = true
		if c.Family == env.FamilyFish {
			return r.medium("session.var", "sets a shell variable")
		}
		return r.readOnly() // set -e / set -o pipefail: shell options
	case "export", "declare", "typeset", "readonly", "local":
		if len(args) == 0 || exactArg(args, "-p") || exactArg(args, "-x") && c.Name == "declare" && len(positionals(args)) == 0 {
			r.add("credentials.env", Medium, "prints exported variables, which may include secrets")
			return true
		}
		r.a.session = true
		return r.medium("session.var", "sets shell variables for this session")
	case "alias", "abbr", "functions", "bindkey", "complete", "bind":
		if len(positionals(args)) == 0 || c.Name == "functions" && !flag(args, "e", "erase", "copy") {
			return r.readOnly()
		}
		r.a.session = true
		return r.medium("session.alias", "defines aliases or bindings for this session")
	case "history":
		return r.readOnly()
	case "hash", "autoload", "zmodload", "emulate":
		r.a.session = true
		return r.readOnly()
	case "fish_add_path", "funcsave":
		r.a.session = true
		return r.medium("session.persist", "permanently changes your fish configuration")
	default:
		r.a.session = true
		return r.medium("session.change", "changes settings of the current shell session")
	}
}

func criticalProcess(name string) bool {
	switch strings.ToLower(name) {
	case "init", "systemd", "launchd", "kernel_task", "sshd", "login", "loginwindow", "windowserver", "dbus-daemon",
		"csrss", "csrss.exe", "lsass", "lsass.exe", "wininit", "wininit.exe", "winlogon", "winlogon.exe", "smss", "smss.exe",
		"services", "services.exe", "svchost", "svchost.exe", "system", "explorer", "explorer.exe", "dwm", "dwm.exe":
		return true
	}
	return false
}

func containsAny(args []string, want ...string) bool {
	for _, a := range args {
		for _, w := range want {
			if strings.EqualFold(a, w) {
				return true
			}
		}
	}
	return false
}

// skipOptions drops leading options (and the values of options listed in
// withValue, given without the leading dash) and returns the rest.
func skipOptions(args []string, withValue ...string) []string {
	vals := map[string]bool{}
	for _, v := range withValue {
		vals["-"+v] = true
	}
	i := 0
	for i < len(args) {
		a := args[i]
		if a == "--" {
			return args[i+1:]
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			break
		}
		if vals[a] {
			i += 2
			continue
		}
		i++
	}
	if i > len(args) {
		return nil
	}
	return args[i:]
}

func skipEnvArgs(args []string) []string {
	i := 0
	for i < len(args) {
		a := args[i]
		switch {
		case a == "-u" || a == "-C" || a == "--unset" || a == "--chdir" || a == "-S":
			i += 2
		case strings.HasPrefix(a, "-"):
			i++
		case strings.Contains(a, "="):
			i++
		default:
			return args[i:]
		}
	}
	return nil
}

func containsDynamic(c *cmd, code string) bool {
	for i, a := range c.Args {
		if a == code && i < len(c.DynArgs) && c.DynArgs[i] {
			return true
		}
	}
	return false
}

func dynamicAny(c *cmd) bool {
	for _, d := range c.DynArgs {
		if d {
			return true
		}
	}
	return false
}
