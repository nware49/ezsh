package safety

import (
	"strings"

	"github.com/nware49/ezsh/internal/env"
)

// psReadOnlyVerbs are cmdlet verbs that never change state.
var psReadOnlyVerbs = map[string]bool{
	"get": true, "select": true, "where": true, "sort": true, "measure": true, "format": true, "test": true,
	"resolve": true, "find": true, "compare": true, "group": true, "convertto": true, "convertfrom": true,
	"join": true, "split": true, "read": true, "show": true, "search": true, "trace": false, "watch": true,
	"wait": true, "foreach": true, "tee": false, "write": true, "out": false, "import": false, "export": false,
	"use": true, "debug": true, "confirm": true, "assert": true,
}

// psReadOnlyCmdlets are specific cmdlets/functions known to be read-only.
var psReadOnlyCmdlets = map[string]bool{
	"out-host": true, "out-string": true, "out-null": true, "out-gridview": true, "out-default": true,
	"start-sleep": true, "help": true, "clear-host": true, "import-csv": true, "import-clixml": true,
	"import-powershelldatafile": true, "set-location": true, "push-location": true, "pop-location": true,
	"invoke-history": false, "prompt": true, "tabexpansion2": true, "more": true, "foreach-object": true,
	"where-object": true, "pause": true, "exit": true,
}

// powershellRules handles cmdlets, functions and PowerShell-specific forms.
func powershellRules(r *rc) bool {
	c, args := r.c, r.c.Args
	name := c.Name
	switch name {
	case "[static]", "[expression]":
		if !r.a.hasFindingFor(c.Text) {
			return r.readOnly()
		}
		r.added = true
		return true
	case "remove-item":
		recurse := psParam(args, "recurse")
		force := psParam(args, "force")
		targets := psPositionals(args)
		for _, t := range targets {
			lt := strings.ToLower(t)
			if strings.HasPrefix(lt, "hklm:") || strings.HasPrefix(lt, "registry::hkey_local_machine") {
				r.add("system.registry", High, "deletes machine-wide registry keys")
				return true
			}
			if strings.HasPrefix(lt, "hkcu:") {
				r.add("system.registry", Medium, "deletes user registry keys")
				return true
			}
			if lt == "env:" || strings.HasPrefix(lt, "env:") || strings.HasPrefix(lt, "variable:") || strings.HasPrefix(lt, "function:") || strings.HasPrefix(lt, "alias:") {
				r.a.session = true
				return r.medium("session.var", "removes session variables or functions")
			}
		}
		if c.FromStdin || len(targets) == 0 && r.stage > 0 {
			if r.p != nil && r.stage > 0 {
				prev := r.p.Stages[r.stage-1]
				for i := r.stage - 1; i >= 0 && (prev.Name == "where-object" || prev.Name == "select-object" || prev.Name == "sort-object"); i-- {
					prev = r.p.Stages[i]
				}
				if prev.Name == "get-childitem" && psParam(prev.Args, "recurse") {
					r.add("delete.recursive", High, "deletes every matching item in all subdirectories")
					return true
				}
			}
			if recurse {
				r.add("delete.recursive", High, "recursively deletes the items piped into it")
			} else {
				r.add("delete.files", Medium, "deletes the items piped into it")
			}
			return true
		}
		return winDeleteRule(r, recurse, force, targets)
	case "clear-content", "clear-item":
		return r.medium("modifies.clear", "erases the contents of files or items")
	case "clear-recyclebin":
		r.add("delete.recyclebin", High, "permanently empties the Recycle Bin")
		return true
	case "clear-eventlog", "remove-eventlog", "limit-eventlog":
		r.add("system.logs", High, "clears or changes Windows event logs")
		return true
	case "new-item", "copy-item", "move-item", "rename-item", "set-content", "add-content", "out-file", "tee-object", "export-csv",
		"export-clixml", "export-alias", "expand-archive", "compress-archive", "new-psdrive", "set-item", "new-temporaryfile", "export-modulemember":
		if name == "tee-object" && !psParam(args, "filepath", "literalpath", "path") {
			if _, ok := psValue(args, "variable"); ok {
				return r.readOnly()
			}
		}
		for _, t := range psPositionals(args) {
			lt := strings.ToLower(t)
			if strings.HasPrefix(lt, "hklm:") {
				r.add("system.registry", High, "changes machine-wide registry keys")
				return true
			}
			switch classifyWritePath(t, r.a.ctx) {
			case pathCriticalFile, pathDevice:
				r.add("modifies.critical", Critical, "overwrites a critical system file")
				return true
			case pathSystem, pathSecurity:
				r.add("modifies.system", High, "writes into a system location ("+t+")")
				return true
			case pathShellStartup:
				r.add("modifies.startup", Medium, "modifies your PowerShell profile")
				return true
			}
			if lt == "$profile" || strings.Contains(lt, "profile.ps1") {
				r.add("modifies.startup", Medium, "modifies your PowerShell profile")
				return true
			}
		}
		if name == "move-item" {
			return r.medium("modifies.move", "moves or renames items (may overwrite)")
		}
		if name == "new-item" {
			return r.medium("modifies.create", "creates files or directories")
		}
		return r.medium("modifies.write", "writes or copies files")
	case "set-itemproperty", "new-itemproperty", "remove-itemproperty", "rename-itemproperty", "copy-itemproperty", "move-itemproperty", "clear-itemproperty":
		joined := strings.ToLower(strings.Join(args, " "))
		if strings.Contains(joined, "hklm:") || strings.Contains(joined, "hkey_local_machine") {
			r.add("system.registry", High, "changes machine-wide registry settings")
			return true
		}
		return r.medium("system.registry", "changes registry or item properties")
	case "stop-process":
		joined := strings.ToLower(strings.Join(args, " "))
		for _, p := range psPositionals(args) {
			if criticalProcess(p) {
				r.add("process.critical", Critical, "kills a critical Windows process (can crash the system)")
				return true
			}
		}
		if len(psPositionals(args)) == 0 && !psParam(args, "name", "id", "inputobject") && r.stage > 0 && r.p != nil {
			prev := r.p.Stages[r.stage-1]
			if prev.Name == "get-process" && len(prev.Args) == 0 {
				r.add("process.killall", Critical, "stops every running process")
				return true
			}
		}
		_ = joined
		return r.medium("process.kill", "stops running processes")
	case "stop-service", "set-service", "new-service", "remove-service", "suspend-service":
		r.add("system.service", High, "stops, changes or removes a Windows service")
		return true
	case "start-service", "restart-service", "resume-service":
		return r.medium("system.service", "starts or restarts a Windows service")
	case "restart-computer", "stop-computer", "rename-computer", "add-computer", "remove-computer", "checkpoint-computer", "restore-computer":
		r.add("system.power", High, "restarts, shuts down or reconfigures the computer")
		return true
	case "set-executionpolicy":
		r.add("security.policy", High, "changes the PowerShell script execution policy")
		return true
	case "format-volume", "clear-disk", "initialize-disk", "remove-partition", "remove-physicaldisk", "remove-virtualdisk", "remove-storagepool", "reset-physicaldisk", "set-disk", "clear-bitlockerautounlock", "disable-bitlocker":
		r.add("disk.format", Critical, "erases, formats or repartitions a disk")
		return true
	case "new-partition", "resize-partition", "set-partition", "new-volume", "set-volume", "repair-volume", "optimize-volume", "dismount-diskimage", "mount-diskimage", "enable-bitlocker", "suspend-bitlocker":
		r.add("disk.change", High, "changes disks, partitions or volumes")
		return true
	case "set-mppreference", "add-mppreference", "remove-mppreference":
		joined := strings.ToLower(strings.Join(args, " "))
		if strings.Contains(joined, "-disable") && !strings.Contains(joined, "$false") || strings.Contains(joined, "exclusion") {
			r.add("security.defender", Critical, "weakens Microsoft Defender protection")
			return true
		}
		r.add("security.defender", High, "changes Microsoft Defender settings")
		return true
	case "set-netfirewallprofile", "disable-netfirewallrule", "new-netfirewallrule", "remove-netfirewallrule", "set-netfirewallrule", "enable-netfirewallrule":
		joined := strings.ToLower(strings.Join(args, " "))
		if name == "set-netfirewallprofile" && strings.Contains(joined, "false") {
			r.add("security.firewall", Critical, "turns off the Windows firewall")
			return true
		}
		r.add("security.firewall", High, "changes firewall rules")
		return true
	case "new-localuser", "set-localuser", "remove-localuser", "enable-localuser", "disable-localuser", "rename-localuser",
		"add-localgroupmember", "remove-localgroupmember", "new-localgroup", "remove-localgroup":
		if strings.Contains(strings.ToLower(strings.Join(args, " ")), "administrators") {
			r.add("system.users.admin", Critical, "changes membership of the Administrators group")
			return true
		}
		r.add("system.users", High, "changes local user accounts or groups")
		return true
	case "invoke-expression":
		if len(args) == 0 {
			return true // fed from the pipeline: pipeline rules decide
		}
		code := strings.Join(args, " ")
		if dynamicAny(c) || len(c.Subst) > 0 {
			for _, s := range c.Subst {
				if downloaderNames[s] {
					r.add("remote.iex", Critical, "downloads code and runs it immediately without review")
					return true
				}
			}
			if strings.Contains(strings.ToLower(code), "downloadstring") || strings.Contains(strings.ToLower(r.a.allText.String()), "downloadstring") {
				r.add("remote.iex", Critical, "downloads code and runs it immediately without review")
				return true
			}
			r.add("dynamic.code", High, "evaluates code that is computed at runtime (Invoke-Expression)")
			return true
		}
		r.a.nested(code, env.FamilyPowerShell, 0)
		r.add("dynamic.iex", Medium, "evaluates a string as code (Invoke-Expression)")
		return true
	case "invoke-command", "start-job", "start-threadjob", "invoke-wmimethod", "invoke-cimmethod":
		if psParam(args, "computername", "session", "cn", "hostname", "vmname", "containerid") {
			r.add("remote.exec", High, "runs commands on remote computers")
			return true
		}
		if name == "invoke-wmimethod" || name == "invoke-cimmethod" {
			r.add("system.wmi", High, "calls WMI methods (can create or terminate processes)")
			return true
		}
		if psParam(args, "filepath") {
			return r.medium("script.run", "runs a script")
		}
		return r.readOnly() // script block analysed separately
	case "start-process":
		verb, _ := psValue(args, "verb")
		if strings.EqualFold(verb, "runas") {
			r.add("privilege.escalation", High, "starts a program as Administrator")
			return true
		}
		return r.medium("app.start", "starts a program")
	case "invoke-item":
		return r.medium("app.open", "opens a file with its default program")
	case "invoke-webrequest", "invoke-restmethod":
		method, _ := psValue(args, "method")
		switch {
		case psParam(args, "outfile"):
			return r.medium("network.download", "downloads to a file")
		case strings.EqualFold(method, "delete"):
			r.add("network.delete", High, "sends a DELETE request")
			return true
		case method != "" && !strings.EqualFold(method, "get") && !strings.EqualFold(method, "head") || psParam(args, "body", "infile", "form"):
			return r.medium("network.send", "sends data to a server")
		}
		if psParam(args, "skipcertificatecheck") {
			r.add("network.insecure", Medium, "disables TLS certificate checks")
			return true
		}
		return r.readOnly()
	case "start-bitstransfer", "new-object":
		if name == "new-object" {
			joined := strings.ToLower(strings.Join(args, " "))
			if strings.Contains(joined, "webclient") {
				return r.readOnly() // the method call that follows is what matters
			}
			if strings.Contains(joined, "-comobject") {
				return r.medium("code.com", "creates a COM object")
			}
			return r.readOnly()
		}
		return r.medium("network.download", "transfers files")
	case "add-type":
		r.add("code.compile", High, "compiles and loads arbitrary .NET code")
		return true
	case "set-variable", "new-variable", "remove-variable", "clear-variable", "set-alias", "new-alias", "import-module", "remove-module", "set-psreadlineoption", "set-psreadlinekeyhandler", "set-strictmode", "update-typedata", "update-formatdata":
		r.a.session = true
		return r.medium("session.change", "changes the current PowerShell session")
	case "install-module", "install-package", "install-script", "update-module", "uninstall-module", "uninstall-package", "save-module", "install-psresource", "update-psresource", "uninstall-psresource", "register-psrepository", "set-psrepository", "register-packagesource":
		if strings.Contains(strings.ToLower(strings.Join(args, " ")), "allusers") {
			r.add("package.install.system", High, "installs modules for all users")
			return true
		}
		return r.medium("package.install", "installs or removes PowerShell modules")
	case "register-scheduledtask", "unregister-scheduledtask", "new-scheduledtask", "set-scheduledtask", "disable-scheduledtask", "enable-scheduledtask", "start-scheduledtask", "stop-scheduledtask":
		r.add("system.tasks", High, "creates, changes or removes scheduled tasks")
		return true
	case "enable-psremoting", "disable-psremoting", "set-wsmaninstance", "enable-wsmancredssp", "set-pssessionconfiguration":
		r.add("security.remoting", High, "changes PowerShell remoting configuration")
		return true
	case "set-date", "set-timezone":
		r.add("system.time", High, "changes the system date, time or time zone")
		return true
	case "set-netipaddress", "new-netipaddress", "remove-netipaddress", "set-dnsclientserveraddress", "disable-netadapter", "enable-netadapter", "set-netadapter", "restart-netadapter", "set-netconnectionprofile", "new-netroute", "remove-netroute":
		r.add("network.config", High, "changes network configuration")
		return true
	case "enable-windowsoptionalfeature", "disable-windowsoptionalfeature", "install-windowsfeature", "uninstall-windowsfeature", "add-windowscapability", "remove-windowscapability", "add-appxpackage", "remove-appxpackage":
		r.add("system.features", High, "adds or removes Windows features or apps")
		return true
	case "get-credential":
		return r.readOnly()
	case "convertfrom-securestring":
		if psParam(args, "asplaintext") {
			r.add("credentials.reveal", High, "converts a secure string (password) to plain text")
			return true
		}
		return r.readOnly()
	case "get-childitem", "get-item":
		for _, t := range psPositionals(args) {
			lt := strings.ToLower(strings.TrimRight(t, `\*`))
			if lt == "env:" || lt == "env" {
				r.add("credentials.env", Medium, "prints all environment variables, which may include secrets")
				return true
			}
		}
		return r.readOnly()
	case "set-location", "push-location", "pop-location":
		r.a.session = true
		return r.readOnly()
	case "set-clipboard":
		return r.medium("modifies.clipboard", "replaces the clipboard contents")
	case "write-output", "write-host", "write-verbose", "write-information", "write-warning", "write-debug", "write-error", "write-progress":
		return r.readOnly()
	}
	if psReadOnlyCmdlets[name] {
		return r.readOnly()
	}
	if verb, _, ok := strings.Cut(name, "-"); ok && !strings.Contains(name, ".") {
		if psReadOnlyVerbs[verb] {
			return r.readOnly()
		}
		switch verb {
		case "remove", "clear", "uninstall", "unregister", "disable", "reset", "dismount", "revoke", "block", "deny", "stop", "suspend", "limit":
			return r.medium("ps.verb."+verb, "`"+c.Raw+"` removes, disables or stops something")
		}
		return false
	}
	return false
}

// hasFindingFor reports whether a finding was already recorded for text.
func (a *analysis) hasFindingFor(text string) bool {
	for _, f := range a.findings {
		if f.Fragment == text || len(text) > 117 && strings.HasPrefix(text, strings.TrimSuffix(f.Fragment, "...")) {
			return true
		}
	}
	return false
}
