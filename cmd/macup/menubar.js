// Native AppKit status item, hosted by the built-in JavaScript for Automation runtime.
ObjC.import("AppKit")
ObjC.import("Foundation")

function run(argv) {
    const app = $.NSApplication.sharedApplication
    app.setActivationPolicy($.NSApplicationActivationPolicyAccessory)
    const status = $.NSStatusBar.systemStatusBar.statusItemWithLength($.NSVariableStatusItemLength)
    installMenu(app, status, function(args, output) {
        const proc = $.NSTask.alloc.init
        proc.launchPath = argv[0]
        proc.arguments = args
        proc.standardInput = $.NSFileHandle.fileHandleWithNullDevice
        proc.standardOutput = output || $.NSFileHandle.fileHandleWithNullDevice
        proc.standardError = $.NSFileHandle.fileHandleWithNullDevice
        if (!proc.launchAndReturnError(null)) throw new Error("cannot launch macup")
        return proc
    })
    $.NSFileHandle.fileHandleWithStandardOutput.writeData($("ready").dataUsingEncoding($.NSUTF8StringEncoding))
    app.run
}

function installMenu(app, status, launch) {
    const routes = [
        ["plan", "Review update plan"],
        ["check", "Check for updates…"],
        ["attention", "Last report · Attention"],
        ["autopilot", "Autopilot…"],
        ["rollback", "Rollback history…"]
    ]
    const menu = $.NSMenu.alloc.initWithTitle("macup")
    menu.autoenablesItems = false
    let pending = null
    let openProcs = []
    let openTimer = null

    function display(badge, headline, summary, info) {
        status.button.title = badge ? "macup " + badge : "macup"
        status.button.toolTip = headline
        status.button.accessibilityLabel = "macup, " + headline + ", " + summary + ", " + info
        title.title = headline
        counts.title = summary
        detail.title = info
    }

    function unavailable() {
        display("?", "Status unavailable", "Check the local configuration", "Refresh to try again")
    }

    // Keep the menu responsive even if a cache read stalls. Poll only during a refresh.
    function refresh() {
        if (pending) return
        try {
            const pipe = $.NSPipe.pipe
            const proc = launch(["menubar", "--json"], pipe)
            pending = {proc: proc, reader: pipe.fileHandleForReading, deadline: $.NSProcessInfo.processInfo.systemUptime + 5}
            $.NSTimer.scheduledTimerWithTimeIntervalTargetSelectorUserInfoRepeats(0.1, controller, "collect:", null, true)
        } catch (err) {
            unavailable()
        }
    }

    function collect(timer) {
        const job = pending
        if (job.proc.running && $.NSProcessInfo.processInfo.systemUptime < job.deadline) return
        timer.invalidate
        pending = null
        try {
            if (job.proc.running) {
                job.proc.terminate
                return unavailable()
            }
            if (job.proc.terminationStatus !== 0) return unavailable()
            const data = job.reader.readDataOfLength(4096)
            const text = $.NSString.alloc.initWithDataEncoding(data, $.NSUTF8StringEncoding)
            const view = JSON.parse(ObjC.unwrap(text))
            if (!view.headline || !view.mode || !Number.isInteger(view.security) || !Number.isInteger(view.snoozed)) return unavailable()
            const security = "Security findings: " + view.security + (view.security_checks_enabled && !view.security_check_incomplete ? "" : " (checks unconfirmed)")
            display(view.badge, view.headline, security + " · " + view.snoozed + " snoozed",
                (view.checked ? "Checked " + view.checked : "Run a check") + " · " + view.mode)
        } catch (err) {
            unavailable()
        } finally {
            job.reader.closeFile
        }
    }

    function method(callback) {
        return {types: ["void", ["id"]], implementation: callback}
    }
    ObjC.registerSubclass({
        name: "MacupMenuController",
        superclass: "NSObject",
        methods: {
            "refresh:": method(refresh),
            "collect:": method(collect),
            "openPage:": method(function(sender) {
                const route = routes[sender.tag]
                if (!route) return
                try {
                    const proc = launch(["open", "--", "macup://" + route[0]])
                    if (!proc) return
                    if (!proc.running) {
                        if (proc.terminationStatus !== 0) detail.title = "Unable to open macup"
                        return
                    }
                    openProcs.push({proc: proc, deadline: $.NSProcessInfo.processInfo.systemUptime + 6})
                    if (!openTimer) openTimer = $.NSTimer.scheduledTimerWithTimeIntervalTargetSelectorUserInfoRepeats(0.1, controller, "checkOpen:", null, true)
                } catch (err) {
                    detail.title = "Unable to open macup"
                }
            }),
            "checkOpen:": method(function(timer) {
                const now = $.NSProcessInfo.processInfo.systemUptime
                openProcs = openProcs.filter(function(job) {
                    if (job.proc.running && now < job.deadline) return true
                    if (job.proc.running) {
                        job.proc.terminate
                        detail.title = "Unable to open macup"
                    } else if (job.proc.terminationStatus !== 0) {
                        detail.title = "Unable to open macup"
                    }
                    return false
                })
                if (openProcs.length === 0) {
                    timer.invalidate
                    openTimer = null
                }
            }),
            "quit:": method(function() {
                if (pending && pending.proc.running) pending.proc.terminate
                if (openTimer) {
                    openTimer.invalidate
                    openTimer = null
                }
                openProcs.forEach(function(job) { if (job.proc.running) job.proc.terminate })
                openProcs = []
                app.terminate(null)
            })
        }
    })
    const controller = $.MacupMenuController.alloc.init
    function row(label, action) {
        const item = $.NSMenuItem.alloc.initWithTitleActionKeyEquivalent(label, action || null, "")
        if (action) item.target = controller
        item.enabled = !!action
        menu.addItem(item)
        return item
    }
    const title = row("macup")
    const counts = row("Loading…")
    const detail = row("Local status")
    menu.addItem($.NSMenuItem.separatorItem)
    routes.forEach(function(route, i) { row(route[1], "openPage:").tag = i })
    menu.addItem($.NSMenuItem.separatorItem)
    row("Refresh cached status", "refresh:")
    row("Quit macup menu", "quit:")
    status.button.title = "macup …"
    status.menu = menu
    refresh()
    $.NSTimer.scheduledTimerWithTimeIntervalTargetSelectorUserInfoRepeats(60, controller, "refresh:", null, true)
}
