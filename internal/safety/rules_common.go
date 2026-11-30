package safety

import (
	"strings"
)

type roCheck func(args []string) bool

func sub(subs ...string) roCheck {
	return func(args []string) bool {
		p := firstPositional(args)
		for _, s := range subs {
			if p == s {
				return true
			}
		}
		return false
	}
}

func noPositional(args []string) bool { return len(positionals(args)) == 0 }

// posixReadOnly lists utilities that only read (nil = always read-only).
var posixReadOnly = map[string]roCheck{
	"ls": nil, "dir": nil, "vdir": nil, "cat": nil, "tac": nil, "head": nil, "tail": nil, "less": nil, "more": nil, "most": nil,
	"grep": nil, "egrep": nil, "fgrep": nil, "rg": nil, "ag": nil, "ack": nil, "zgrep": nil, "zcat": nil, "bzcat": nil, "xzcat": nil,
	"fd":     func(a []string) bool { return !flag(a, "xX", "exec", "exec-batch") },
	"fdfind": func(a []string) bool { return !flag(a, "xX", "exec", "exec-batch") },
	"locate": nil, "plocate": nil, "mlocate": nil, "which": nil, "whereis": nil, "type": nil, "file": nil, "whence": nil, "where": nil,
	"stat": nil, "wc": nil, "du": nil, "df": nil, "free": nil, "uptime": nil, "uname": nil, "whoami": nil, "id": nil, "groups": nil,
	"users": nil, "who": nil, "w": nil, "last": nil, "lastlog": nil, "cal": nil, "pwd": nil, "echo": nil, "printf": nil, "print": nil,
	"true": nil, "false": nil, "test": nil, "[": nil, "[[": nil, ":": nil, "ps": nil, "pgrep": nil, "pidof": nil, "top": nil, "htop": nil,
	"btop": nil, "atop": nil, "glances": nil, "lsof": nil, "ss": nil, "netstat": nil, "ping": nil, "ping6": nil, "traceroute": nil,
	"tracepath": nil, "mtr": nil, "dig": nil, "nslookup": nil, "host": nil, "whois": nil, "drill": nil,
	"cut": nil, "tr": nil, "jq": nil, "gojq": nil, "jless": nil, "column": nil, "tree": nil, "basename": nil, "dirname": nil,
	"realpath": nil, "readlink": nil, "md5sum": nil, "sha1sum": nil, "sha224sum": nil, "sha256sum": nil, "sha384sum": nil, "sha512sum": nil,
	"shasum": nil, "md5": nil, "cksum": nil, "b2sum": nil, "sum": nil, "diff": nil, "cmp": nil, "comm": nil, "colordiff": nil, "delta": nil,
	"xxd": nil, "hexdump": nil, "hd": nil, "od": nil, "strings": nil, "nl": nil, "fold": nil, "fmt": nil, "paste": nil, "join": nil,
	"seq": nil, "expand": nil, "unexpand": nil, "rev": nil, "shuf": nil, "numfmt": nil, "bc": nil, "dc": nil, "expr": nil, "factor": nil,
	"sleep": nil, "man": nil, "help": nil, "info": nil, "tldr": nil, "apropos": nil, "whatis": nil, "lsblk": nil, "blkid": nil,
	"findmnt": nil, "lscpu": nil, "lsusb": nil, "lspci": nil, "lsmod": nil, "lshw": nil, "dmidecode": nil, "nproc": nil, "arch": nil,
	"getconf": nil, "locale": nil, "tty": nil, "sw_vers": nil, "system_profiler": nil, "vm_stat": nil, "iostat": nil, "vmstat": nil,
	"mpstat": nil, "sar": nil, "nvidia-smi": nil, "sensors": nil, "mdfind": nil, "mdls": nil, "pbpaste": nil, "zipinfo": nil,
	"base64": nil, "base32": nil, "iconv": nil, "dos2unix": func(a []string) bool { return false }, "yes": nil, "printenv": nil,
	"getent": nil, "lsattr": nil, "getfacl": nil, "namei": nil, "env": nil, "journalctl": func(a []string) bool {
		return !argPrefix(a, "--vacuum", "--rotate", "--flush", "--sync", "--relinquish", "--setup-keys")
	},
	"dmesg":   func(a []string) bool { return !flag(a, "cCD", "clear", "read-clear", "console-off") },
	"yq":      func(a []string) bool { return !flag(a, "i", "inplace") },
	"xmllint": func(a []string) bool { return !longFlag(a, "output") }, "bat": nil, "batcat": nil, "glow": nil,
	"pstree": nil, "watch": nil, "nmap": nil, "openssl": func(a []string) bool {
		s := firstPositional(a)
		return (s == "x509" || s == "s_client" || s == "version" || s == "verify" || s == "dgst" || s == "list") && !flag(a, "", "out")
	},
	"ssh-keygen": func(a []string) bool { return flag(a, "lFE", "") && !flag(a, "R", "") },
	"ssh-add":    func(a []string) bool { return flag(a, "lL", "") },
	"git-lfs":    sub("ls-files", "env", "status", "version"),
	"gpg":        func(a []string) bool { return flag(a, "k", "list-keys", "list-secret-keys", "fingerprint", "verify") },
	"code": func(a []string) bool {
		return longFlag(a, "list-extensions", "status", "version")
	},
	"systemd-analyze": nil, "loginctl": sub("list-sessions", "list-users", "show-session", "session-status", "user-status"),
	"exit": nil, "return": nil, "break": nil, "continue": nil, "wait": nil, "jobs": nil, "fg": nil, "bg": nil, "read": nil,
	"shift": nil, "getopts": nil, "let": nil, "times": nil, "caller": nil, "dirs": nil, "compgen": nil, "string": nil, "math": nil,
	"count": nil, "contains": nil, "status": nil, "argparse": nil, "set_color": nil, "prompt_pwd": nil, "path": nil, "random": nil,
}

// commonRules handles cross-platform developer tools.
func commonRules(r *rc) bool {
	c, args := r.c, r.c.Args
	switch c.Name {
	case "git":
		return gitRule(r)
	case "docker", "podman", "nerdctl":
		return dockerRule(r)
	case "docker-compose":
		ic := append([]string{"compose"}, args...)
		r.c = &cmd{Name: "docker", Raw: "docker-compose", Args: ic, Family: c.Family, Text: c.Text, Subst: c.Subst}
		return dockerRule(r)
	case "kubectl", "oc", "k":
		return kubectlRule(r)
	case "helm":
		switch firstPositional(args) {
		case "list", "ls", "status", "history", "get", "show", "search", "template", "lint", "version", "env", "dependency":
			return r.readOnly()
		case "uninstall", "delete", "del", "un":
			r.add("cluster.delete", High, "uninstalls a Helm release from the cluster")
			return true
		}
		return r.medium("cluster.change", "changes Kubernetes releases")
	case "terraform", "tofu", "terragrunt", "pulumi":
		s := firstPositional(args)
		switch {
		case s == "destroy" || s == "apply" && exactArg(args, "-destroy") || s == "down":
			r.add("infra.destroy", Critical, "destroys all managed infrastructure")
		case s == "apply" || s == "up":
			if exactArg(args, "-auto-approve", "--yes", "-y") {
				r.add("infra.apply", High, "changes real infrastructure without asking for approval")
			} else {
				r.add("infra.apply", High, "changes real infrastructure")
			}
		case s == "state" && containsAny(args, "rm", "mv", "push", "replace-provider"):
			r.add("infra.state", High, "edits infrastructure state")
		case s == "plan" || s == "show" || s == "output" || s == "version" || s == "validate" || s == "providers" || s == "graph" || s == "preview" ||
			s == "state" && containsAny(args, "list", "show", "pull") || s == "fmt" && exactArg(args, "-check"):
			return r.readOnly()
		default:
			return r.medium("infra.change", "changes infrastructure configuration or state")
		}
		return true
	case "aws":
		return awsRule(r)
	case "gcloud", "az", "doctl", "flyctl", "fly", "heroku", "vercel", "netlify", "wrangler":
		joined := " " + strings.Join(args, " ") + " "
		for _, w := range []string{" delete ", " destroy ", " remove ", " rm ", " purge ", " terminate "} {
			if strings.Contains(joined, w) {
				r.add("cloud.delete", High, "deletes cloud resources")
				return true
			}
		}
		for _, w := range []string{" list ", " describe ", " show ", " get ", " info ", " status ", " logs ", " version ", " whoami ", " account "} {
			if strings.Contains(joined, w) {
				return r.readOnly()
			}
		}
		return r.medium("cloud.change", "changes cloud resources or configuration")
	case "gh", "glab":
		return ghRule(r)
	case "npm", "pnpm", "yarn", "bun", "npx", "pnpx", "bunx":
		return npmRule(r)
	case "pip", "pip3", "pipx", "uv", "poetry", "conda", "mamba", "micromamba", "pdm", "rye", "hatch":
		return pipRule(r)
	case "cargo", "rustup", "go", "dotnet", "mvn", "gradle", "gradlew", "make", "cmake", "ninja", "bazel", "just", "gem", "bundle", "composer", "swift", "mix", "deno task":
		return buildToolRule(r)
	case "brew", "port", "apt", "apt-get", "aptitude", "apt-cache", "dnf", "yum", "zypper", "pacman", "yay", "paru", "apk", "snap", "flatpak",
		"nix-env", "nix", "emerge", "dpkg", "rpm", "winget", "choco", "scoop", "pkg", "xbps-install", "xbps-remove", "mas", "sdk":
		return pkgRule(r)
	case "ollama":
		switch firstPositional(args) {
		case "list", "ls", "ps", "show", "help", "--version", "-v":
			return r.readOnly()
		case "rm", "stop":
			return r.medium("model.remove", "removes or stops a local model")
		case "push":
			r.add("model.publish", High, "publishes a model to a registry")
			return true
		}
		return r.medium("model.change", "pulls, runs or serves models")
	case "codex", "claude", "aider", "copilot":
		return r.medium("agent.run", "starts an AI coding agent that can change files")
	case "rsync", "scp", "sftp", "ftp":
		return copyMoveRule(r)
	case "mysql", "psql", "sqlite3", "mongosh", "mongo", "redis-cli", "sqlcmd", "clickhouse-client", "duckdb":
		joined := strings.ToUpper(strings.Join(args, " "))
		for _, w := range []string{"DROP ", "TRUNCATE ", "DELETE ", "FLUSHALL", "FLUSHDB", "DROPDATABASE", "DROP DATABASE"} {
			if strings.Contains(joined, w) {
				r.add("db.destroy", High, "deletes database data")
				return true
			}
		}
		return r.medium("db.connect", "connects to a database")
	}
	return false
}

func gitRule(r *rc) bool {
	args := r.c.Args
	// skip global options: -C dir, -c k=v, --git-dir=, --work-tree=, --no-pager, -P
	i := 0
	for i < len(args) {
		a := args[i]
		if a == "-C" || a == "-c" || a == "--git-dir" || a == "--work-tree" || a == "--namespace" {
			i += 2
			continue
		}
		if strings.HasPrefix(a, "-") {
			i++
			continue
		}
		break
	}
	if i >= len(args) {
		return r.readOnly()
	}
	s, rest := args[i], args[i+1:]
	switch s {
	case "status", "log", "diff", "show", "blame", "annotate", "shortlog", "describe", "rev-parse", "rev-list", "ls-files", "ls-tree",
		"ls-remote", "grep", "cat-file", "whatchanged", "count-objects", "cherry", "name-rev", "for-each-ref", "show-ref", "var",
		"help", "version", "fsck", "verify-commit", "verify-tag", "merge-base", "range-diff", "check-ignore", "check-attr",
		"show-branch", "difftool", "instaweb", "request-pull", "archive", "bugreport", "diagnose", "range":
		if s == "archive" && (exactArg(rest, "-o") || argPrefix(rest, "--output")) {
			return r.medium("vcs.write", "writes an archive file")
		}
		return r.readOnly()
	case "branch":
		switch {
		case exactArg(rest, "-D") || exactArg(rest, "-d") && exactArg(rest, "-f", "--force") || longFlag(rest, "delete") && exactArg(rest, "--force", "-f"):
			r.add("vcs.branch.force-delete", High, "force-deletes branches, losing unmerged commits")
		case flag(rest, "d", "delete"):
			r.add("vcs.branch.delete", Medium, "deletes branches")
		case flag(rest, "mMcCu", "move", "copy", "set-upstream-to", "unset-upstream", "edit-description") || len(positionals(rest)) > 0 && !flag(rest, "lar", "list", "all", "remotes", "contains", "merged", "no-merged", "points-at"):
			r.add("vcs.branch", Medium, "creates, renames or configures branches")
		default:
			return r.readOnly()
		}
		return true
	case "tag":
		if flag(rest, "d", "delete") {
			return r.medium("vcs.tag.delete", "deletes tags")
		}
		if len(positionals(rest)) > 0 && !flag(rest, "l", "list", "contains", "points-at", "merged") {
			return r.medium("vcs.tag", "creates tags")
		}
		return r.readOnly()
	case "remote":
		switch firstPositional(rest) {
		case "", "show", "get-url":
			return r.readOnly()
		}
		return r.medium("vcs.remote", "changes remotes")
	case "config":
		joined := strings.Join(rest, " ")
		if strings.Contains(joined, "credential.helper") && strings.Contains(joined, "store") {
			r.add("credentials.plaintext", High, "stores Git credentials in plain text")
			return true
		}
		if flag(rest, "l", "get", "get-all", "list", "get-regexp", "get-urlmatch") || len(positionals(rest)) == 1 && !flag(rest, "", "unset", "unset-all", "add", "replace-all", "remove-section", "rename-section", "edit") {
			return r.readOnly()
		}
		return r.medium("vcs.config", "changes Git configuration")
	case "stash":
		switch firstPositional(rest) {
		case "list", "show":
			return r.readOnly()
		case "drop", "clear":
			r.add("vcs.stash.drop", High, "permanently deletes stashed changes")
			return true
		}
		return r.medium("vcs.stash", "stashes or applies changes")
	case "reset":
		if exactArg(rest, "--hard") {
			r.add("vcs.reset.hard", High, "discards all uncommitted changes (no undo)")
			return true
		}
		return r.medium("vcs.reset", "moves the branch pointer or unstages changes")
	case "clean":
		if flag(rest, "n", "dry-run") {
			return r.readOnly()
		}
		if flag(rest, "x", "") {
			r.add("vcs.clean", High, "permanently deletes untracked and ignored files")
		} else {
			r.add("vcs.clean", High, "permanently deletes untracked files")
		}
		return true
	case "checkout":
		dd := indexOf(rest, "--")
		if dd < len(rest)-1 && rest[dd] == "--" || flag(rest, "f", "force") || exactArg(rest, ".") {
			r.add("vcs.discard", High, "discards uncommitted changes in your files")
			return true
		}
		return r.medium("vcs.checkout", "switches branches or restores files")
	case "restore":
		if flag(rest, "S", "staged") && !flag(rest, "W", "worktree") {
			return r.medium("vcs.unstage", "unstages changes")
		}
		r.add("vcs.discard", High, "discards uncommitted changes in your files")
		return true
	case "push":
		joined := " " + strings.Join(rest, " ") + " "
		switch {
		case longFlag(rest, "force", "mirror", "prune") || exactArg(rest, "-f") || strings.Contains(joined, " +"):
			r.add("vcs.push.force", High, "force-pushes, overwriting history on the remote")
		case longFlag(rest, "delete") || exactArg(rest, "-d") || strings.Contains(joined, " :"):
			r.add("vcs.push.delete", High, "deletes branches or tags on the remote")
		case longFlag(rest, "force-with-lease", "force-if-includes"):
			r.add("vcs.push.lease", Medium, "force-pushes (with lease) to the remote")
		default:
			r.add("vcs.push", Medium, "publishes commits to a remote repository")
		}
		return true
	case "filter-branch", "filter-repo":
		r.add("vcs.rewrite", High, "rewrites the entire repository history")
		return true
	case "reflog":
		if containsAny(rest, "expire", "delete") {
			r.add("vcs.reflog", High, "deletes recovery history (reflog)")
			return true
		}
		return r.readOnly()
	case "update-ref":
		if flag(rest, "d", "") {
			r.add("vcs.ref.delete", High, "deletes a ref")
			return true
		}
		return r.medium("vcs.ref", "changes refs directly")
	case "gc", "prune":
		if strings.Contains(strings.Join(rest, " "), "now") {
			return r.medium("vcs.prune", "permanently prunes unreachable objects")
		}
		return r.medium("vcs.gc", "compacts the repository")
	case "rebase":
		return r.medium("vcs.rebase", "rewrites commit history")
	case "worktree":
		switch firstPositional(rest) {
		case "list":
			return r.readOnly()
		case "remove":
			if flag(rest, "f", "force") {
				r.add("vcs.worktree", High, "removes a worktree, discarding its changes")
				return true
			}
		}
		return r.medium("vcs.worktree", "changes worktrees")
	case "submodule":
		if containsAny(rest, "status", "summary") {
			return r.readOnly()
		}
		if firstPositional(rest) == "foreach" {
			r.a.nested(strings.Join(positionals(rest)[1:], " "), r.c.Family, 0)
		}
		return r.medium("vcs.submodule", "changes submodules")
	case "rm":
		if flag(rest, "r", "") {
			return r.medium("vcs.rm", "removes files from the repository and disk")
		}
		return r.medium("vcs.rm", "removes files from the repository")
	}
	return r.medium("vcs.change", "changes the repository (git "+s+")")
}

func dockerRule(r *rc) bool {
	args := r.c.Args
	i := 0
	for i < len(args) && strings.HasPrefix(args[i], "-") {
		if args[i] == "-H" || args[i] == "--host" || args[i] == "--context" || args[i] == "-c" || args[i] == "--config" || args[i] == "-l" || args[i] == "--log-level" {
			i++
		}
		i++
	}
	if i >= len(args) {
		return r.readOnly()
	}
	s, rest := args[i], args[i+1:]
	sub2 := firstPositional(rest)
	allContainers := false
	for _, n := range r.c.Subst {
		if n == "docker" || n == "podman" {
			allContainers = true
		}
	}
	switch s {
	case "ps", "images", "inspect", "logs", "stats", "version", "info", "top", "port", "history", "events", "diff", "search", "login --help":
		return r.readOnly()
	case "container", "image", "volume", "network", "system", "builder", "buildx", "compose", "context", "plugin", "node", "service", "stack", "secret", "config", "manifest", "machine":
		switch sub2 {
		case "ls", "list", "ps", "inspect", "logs", "top", "port", "stats", "diff", "history", "df", "info", "events", "show", "config", "images", "version", "du", "use --help":
			return r.readOnly()
		case "prune":
			switch {
			case s == "volume" || s == "system" && (flag(rest, "a", "all") || longFlag(rest, "volumes")):
				r.add("container.prune", High, "permanently deletes Docker data (unused images/volumes)")
			case s == "system" || s == "image" && flag(rest, "a", "all"):
				r.add("container.prune", High, "deletes all unused images, containers and networks")
			default:
				r.add("container.prune", Medium, "deletes unused Docker objects")
			}
			return true
		case "rm", "remove":
			if s == "volume" {
				r.add("container.volume.rm", High, "deletes volume data permanently")
				return true
			}
			return r.medium("container.rm", "deletes Docker objects")
		case "down":
			if flag(rest, "v", "volumes") {
				r.add("container.down.volumes", High, "stops the stack and deletes its volumes (data)")
				return true
			}
			return r.medium("container.down", "stops and removes the stack's containers")
		}
		return r.medium("container.change", "changes Docker resources")
	case "rm":
		if allContainers {
			r.add("container.rm.all", High, "removes all containers")
			return true
		}
		return r.medium("container.rm", "deletes containers")
	case "rmi":
		if allContainers {
			r.add("container.rmi.all", High, "removes all images")
			return true
		}
		return r.medium("container.rmi", "deletes images")
	case "kill", "stop", "restart", "pause", "unpause":
		if allContainers {
			r.add("container.stop.all", Medium, "stops all containers")
			return true
		}
		return r.medium("container.stop", "stops or restarts containers")
	case "run", "create":
		joined := " " + strings.Join(rest, " ") + " "
		if longFlag(rest, "privileged") {
			r.add("container.privileged", High, "runs a privileged container with full access to the host")
			return true
		}
		for _, m := range []string{" /:/", "=/:/", "/var/run/docker.sock", " /etc:", " -v /:", "--volume /:", "type=bind,source=/,", "src=/,"} {
			if strings.Contains(joined, m) {
				r.add("container.hostmount", High, "mounts the host filesystem or Docker socket into a container")
				return true
			}
		}
		if strings.Contains(joined, "--pid=host") || strings.Contains(joined, "--network=host") || strings.Contains(joined, "--net=host") {
			r.add("container.hostns", Medium, "shares the host's process or network namespace")
			return true
		}
		return r.medium("container.run", "starts a container")
	case "login":
		return r.medium("credentials.store", "stores registry credentials")
	case "push":
		return r.medium("container.push", "publishes an image to a registry")
	case "exec":
		return r.medium("container.exec", "runs a command inside a container")
	}
	return r.medium("container.change", "changes Docker state (docker "+s+")")
}

func kubectlRule(r *rc) bool {
	args := r.c.Args
	s := firstPositional(args)
	switch s {
	case "get", "describe", "logs", "top", "explain", "version", "cluster-info", "api-resources", "api-versions", "auth", "diff", "events", "wait":
		return r.readOnly()
	case "config":
		switch firstPositional(args[indexOf(args, "config")+1:]) {
		case "view", "get-contexts", "current-context", "get-clusters", "get-users":
			return r.readOnly()
		}
		return r.medium("cluster.config", "changes kubeconfig")
	case "delete":
		if exactArg(args, "--all", "-A", "--all-namespaces") || containsAny(args, "namespace", "ns", "node", "nodes", "pv", "crd") {
			r.add("cluster.delete", Critical, "deletes cluster resources broadly (namespaces, nodes or --all)")
		} else {
			r.add("cluster.delete", High, "deletes Kubernetes resources")
		}
		return true
	case "drain", "cordon", "taint", "uncordon":
		r.add("cluster.nodes", High, "changes node scheduling")
		return true
	}
	return r.medium("cluster.change", "changes Kubernetes resources (kubectl "+s+")")
}

func awsRule(r *rc) bool {
	pos := positionals(r.c.Args)
	if len(pos) < 2 {
		if len(pos) == 1 && pos[0] == "configure" {
			return r.medium("cloud.config", "changes AWS CLI configuration")
		}
		return r.readOnly()
	}
	svc, op := pos[0], pos[1]
	switch {
	case svc == "s3" && op == "ls", svc == "sts", strings.HasPrefix(op, "describe-"), strings.HasPrefix(op, "list-"), strings.HasPrefix(op, "get-") && op != "get-secret-value", strings.HasPrefix(op, "head-"):
		return r.readOnly()
	case op == "get-secret-value" || op == "get-parameter" && exactArg(r.c.Args, "--with-decryption"):
		r.add("credentials.cloud", High, "prints a secret value")
	case svc == "s3" && op == "rb" && exactArg(r.c.Args, "--force"):
		r.add("cloud.delete", Critical, "deletes an S3 bucket and everything in it")
	case svc == "s3" && (op == "rm" && exactArg(r.c.Args, "--recursive") || op == "sync" && exactArg(r.c.Args, "--delete")):
		r.add("cloud.delete", High, "deletes S3 objects in bulk")
	case strings.HasPrefix(op, "delete-") || strings.HasPrefix(op, "terminate-") || strings.HasPrefix(op, "remove-") || strings.HasPrefix(op, "deregister-") || svc == "s3" && (op == "rm" || op == "rb"):
		r.add("cloud.delete", High, "deletes or terminates AWS resources")
	default:
		return r.medium("cloud.change", "changes AWS resources")
	}
	return true
}

func ghRule(r *rc) bool {
	args := r.c.Args
	pos := positionals(args)
	if len(pos) == 0 {
		return r.readOnly()
	}
	area := pos[0]
	act := ""
	if len(pos) > 1 {
		act = pos[1]
	}
	switch {
	case area == "auth" && act == "token":
		r.add("credentials.token", High, "prints your GitHub token")
	case area == "repo" && act == "delete":
		r.add("forge.delete", Critical, "permanently deletes a repository")
	case act == "delete" || act == "remove":
		r.add("forge.delete", High, "deletes resources on the forge")
	case area == "api":
		if m, ok := valueAfter(args, "-X", "--method"); ok && !strings.EqualFold(m, "GET") {
			if strings.EqualFold(m, "DELETE") {
				r.add("forge.api.delete", High, "sends a DELETE request to the API")
			} else {
				r.add("forge.api.write", Medium, "sends a write request to the API")
			}
			return true
		}
		if flag(args, "fF", "field", "raw-field", "input") {
			return r.medium("forge.api.write", "sends a write request to the API")
		}
		return r.readOnly()
	case act == "list" || act == "view" || act == "status" || act == "diff" || act == "checks" || area == "status" || act == "ls" || area == "search" || area == "browse":
		return r.readOnly()
	default:
		return r.medium("forge.change", "changes things on GitHub/GitLab")
	}
	return true
}

func npmRule(r *rc) bool {
	c, args := r.c, r.c.Args
	if c.Name == "npx" || c.Name == "pnpx" || c.Name == "bunx" {
		return r.medium("package.exec", "downloads and runs a package")
	}
	s := firstPositional(args)
	switch s {
	case "", "ls", "list", "ll", "la", "outdated", "view", "info", "show", "v", "search", "s", "find", "root", "bin", "prefix", "why",
		"explain", "doctor", "help", "ping", "whoami", "fund", "query", "licenses", "docs", "repo", "bugs":
		if s == "" && c.Name == "yarn" {
			return r.medium("package.install", "installs dependencies")
		}
		return r.readOnly()
	case "config":
		if containsAny(args, "get", "list", "ls") {
			return r.readOnly()
		}
		return r.medium("package.config", "changes package manager configuration")
	case "audit":
		if containsAny(args, "fix") {
			return r.medium("package.install", "changes installed dependency versions")
		}
		return r.readOnly()
	case "publish", "unpublish", "deprecate", "dist-tag":
		r.add("package.publish", High, "publishes or changes a package on the public registry")
		return true
	case "run", "run-script", "start", "test", "t", "exec", "x", "dlx", "create", "init", "dev", "build":
		return r.medium("package.script", "runs project scripts")
	case "cache":
		return r.medium("package.cache", "changes the package cache")
	}
	if exactArg(args, "-g", "--global") {
		return r.medium("package.install.global", "installs or removes packages globally")
	}
	return r.medium("package.install", "installs, updates or removes packages")
}

func pipRule(r *rc) bool {
	c, args := r.c, r.c.Args
	pos := positionals(args)
	if c.Name == "uv" && len(pos) > 0 && pos[0] == "pip" {
		pos = pos[1:]
	}
	s := ""
	if len(pos) > 0 {
		s = pos[0]
	}
	if c.Name == "conda" || c.Name == "mamba" || c.Name == "micromamba" {
		switch s {
		case "list", "info", "search", "env":
			if s == "env" && containsAny(args, "remove", "create", "update") {
				break
			}
			return r.readOnly()
		case "activate", "deactivate":
			r.a.session = true
			return r.readOnly()
		case "remove", "uninstall":
			return r.medium("package.remove", "removes packages")
		}
		return r.medium("package.install", "changes a conda environment")
	}
	switch s {
	case "list", "show", "freeze", "check", "inspect", "search", "index", "debug", "hash", "tree", "version", "--version", "help", "":
		return r.readOnly()
	case "config":
		if containsAny(args, "list", "get", "debug") {
			return r.readOnly()
		}
		return r.medium("package.config", "changes pip configuration")
	case "cache":
		if containsAny(args, "list", "dir", "info") {
			return r.readOnly()
		}
		return r.medium("package.cache", "changes the package cache")
	case "install", "add", "sync":
		if longFlag(args, "break-system-packages") {
			r.add("package.system", High, "installs into the system Python, which can break OS tools")
			return true
		}
		return r.medium("package.install", "installs Python packages")
	case "uninstall", "remove":
		return r.medium("package.remove", "removes Python packages")
	case "run":
		return r.medium("package.exec", "runs a tool or script")
	}
	return r.medium("package.change", "changes Python packages or environments")
}

func buildToolRule(r *rc) bool {
	c, args := r.c, r.c.Args
	s := firstPositional(args)
	if c.Name == "go" {
		switch s {
		case "version", "list", "doc", "vet", "help":
			return r.readOnly()
		case "env":
			if exactArg(args, "-w", "-u") {
				return r.medium("build.config", "changes Go environment settings")
			}
			return r.readOnly()
		case "mod":
			if containsAny(args, "graph", "why", "verify") {
				return r.readOnly()
			}
		}
	}
	if c.Name == "cargo" {
		switch s {
		case "tree", "metadata", "search", "version", "--version", "verify-project", "locate-project", "pkgid":
			return r.readOnly()
		case "publish", "yank", "owner":
			r.add("package.publish", High, "publishes or changes a crate on crates.io")
			return true
		}
	}
	if c.Name == "rustup" && containsAny(args, "show", "list", "--version", "which") {
		return r.readOnly()
	}
	if c.Name == "dotnet" && (s == "--info" || s == "--list-sdks" || s == "--list-runtimes" || s == "list") {
		return r.readOnly()
	}
	if c.Name == "make" && flag(args, "nq", "dry-run", "just-print", "question") {
		return r.readOnly()
	}
	if c.Name == "gem" && (s == "list" || s == "search" || s == "info" || s == "env" || s == "contents") {
		return r.readOnly()
	}
	if s == "publish" || s == "push" && c.Name == "gem" {
		r.add("package.publish", High, "publishes a package")
		return true
	}
	return r.medium("build.run", "builds, runs or installs project code")
}

func pkgRule(r *rc) bool {
	c, args := r.c, r.c.Args
	s := strings.ToLower(firstPositional(args))
	system := false
	switch c.Name {
	case "apt", "apt-get", "aptitude", "dnf", "yum", "zypper", "pacman", "yay", "paru", "apk", "emerge", "dpkg", "rpm", "xbps-install", "xbps-remove", "pkg":
		system = true
	}
	if c.Name == "apt-cache" {
		return r.readOnly()
	}
	if c.Name == "pacman" || c.Name == "yay" || c.Name == "paru" {
		joined := strings.Join(args, " ")
		switch {
		case strings.HasPrefix(joined, "-Q") || strings.HasPrefix(joined, "-Ss") || strings.HasPrefix(joined, "-Si") || strings.HasPrefix(joined, "-F"):
			return r.readOnly()
		case strings.HasPrefix(joined, "-R"):
			r.add("package.remove.system", High, "removes system packages")
			return true
		}
		return r.medium("package.install.system", "installs or upgrades system packages")
	}
	if c.Name == "dpkg" {
		switch {
		case flag(args, "lLsSp", "list", "listfiles", "status", "search", "get-selections", "print-architecture", "print-foreign-architectures", "contents", "info"):
			return r.readOnly()
		case flag(args, "rP", "remove", "purge") || argPrefix(args, "--force"):
			r.add("package.remove.system", High, "removes system packages")
			return true
		}
		return r.medium("package.install.system", "installs system packages")
	}
	if c.Name == "rpm" {
		switch {
		case flag(args, "q", "query", "verify") || flag(args, "V", ""):
			return r.readOnly()
		case flag(args, "e", "erase") || longFlag(args, "nodeps", "force"):
			r.add("package.remove.system", High, "removes system packages")
			return true
		}
		return r.medium("package.install.system", "installs system packages")
	}
	switch s {
	case "", "list", "ls", "search", "show", "info", "policy", "depends", "rdepends", "changelog", "outdated", "doctor", "config",
		"deps", "uses", "leaves", "desc", "cat", "home", "repolist", "provides", "whatprovides", "find", "status", "which", "prefix",
		"--prefix", "--cellar", "--repository", "check-update", "export", "source", "connections", "services", "checkup", "query", "describe",
		"history", "tap-info", "versions", "--info", "features", "upgradable", "list-installed":
		if s == "services" && containsAny(args, "stop", "start", "restart", "run", "cleanup") {
			return r.medium("system.service", "starts or stops services")
		}
		if s == "export" {
			return r.medium("package.export", "exports the package list to a file")
		}
		if s == "" && c.Name != "brew" {
			return r.readOnly()
		}
		return r.readOnly()
	case "remove", "purge", "autoremove", "erase", "uninstall", "rm", "del", "remove-orphans", "zap", "autoclean":
		if system {
			for _, a := range args {
				if strings.ContainsAny(a, "*?") {
					r.add("package.remove.wildcard", Critical, "removes system packages matching a wildcard")
					return true
				}
			}
			r.add("package.remove.system", High, "removes system packages")
			return true
		}
		return r.medium("package.remove", "removes packages")
	}
	if system {
		if exactArg(args, "-y", "--yes", "--assume-yes", "--noconfirm") {
			r.add("package.install.system", Medium, "installs or upgrades system packages without asking")
			return true
		}
		return r.medium("package.install.system", "installs or upgrades system packages")
	}
	return r.medium("package.install", "installs, upgrades or changes packages")
}
