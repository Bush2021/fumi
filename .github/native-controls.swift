// Native AppKit controls on this macOS, as a reference for kit's look.
import AppKit

let app = NSApplication.shared
app.setActivationPolicy(.regular)
let dark = CommandLine.arguments.count > 1 && CommandLine.arguments[1] == "dark"
app.appearance = NSAppearance(named: dark ? .darkAqua : .aqua)

let win = NSWindow(contentRect: NSRect(x: 40, y: 60, width: 900, height: 560),
                   styleMask: [.titled, .closable, .resizable, .fullSizeContentView], backing: .buffered, defer: false)
win.titlebarAppearsTransparent = true
win.title = "Reference"

func report(_ name: String, _ v: NSView) {
    v.layoutSubtreeIfNeeded()
    print(name, "fitting", v.fittingSize, "frame", v.frame.size)
}

let push = NSButton(title: "取消", target: nil, action: nil)
let def = NSButton(title: "发送", target: nil, action: nil); def.keyEquivalent = "\r"
let large = NSButton(title: "写邮件", target: nil, action: nil); large.controlSize = .large; large.bezelColor = .controlAccentColor
let search = NSSearchField(); search.placeholderString = "搜索邮件"; search.widthAnchor.constraint(equalToConstant: 260).isActive = true
let off = NSButton(checkboxWithTitle: "不勾选", target: nil, action: nil)
let on = NSButton(checkboxWithTitle: "勾选", target: nil, action: nil); on.state = .on
let mixed = NSButton(checkboxWithTitle: "", target: nil, action: nil); mixed.allowsMixedState = true; mixed.state = .mixed
let seg = NSSegmentedControl(labels: ["重要 2", "通知", "订阅", "其他"], trackingMode: .selectOne, target: nil, action: nil); seg.selectedSegment = 0
let pop = NSPopUpButton(); pop.addItems(withTitles: ["每 5 分钟", "每小时"])
let field = NSTextField(string: "me@example.org"); field.widthAnchor.constraint(equalToConstant: 260).isActive = true
let sw = NSSwitch(); sw.state = .on
let swMini = NSSwitch(); swMini.controlSize = .mini
let radio = NSButton(radioButtonWithTitle: "单选", target: nil, action: nil); radio.state = .on

let rows: [[NSView]] = [[push, def, large], [search, field], [off, on, mixed, radio], [seg, pop], [sw, swMini]]
let stack = NSStackView(views: rows.map { r in let s = NSStackView(views: r); s.spacing = 16; return s })
stack.orientation = .vertical; stack.alignment = .leading; stack.spacing = 24
stack.translatesAutoresizingMaskIntoConstraints = false

// A source list as Finder's sidebar, for row heights and selection.
let outline = NSTableView()
outline.style = .sourceList
let col = NSTableColumn(identifier: .init("c")); outline.addTableColumn(col); outline.headerView = nil
final class DS: NSObject, NSTableViewDataSource, NSTableViewDelegate {
    let items = ["收件箱", "草稿", "已发送", "归档"]
    func numberOfRows(in t: NSTableView) -> Int { items.count }
    func tableView(_ t: NSTableView, viewFor c: NSTableColumn?, row: Int) -> NSView? {
        let cell = NSTableCellView()
        let img = NSImageView(image: NSImage(systemSymbolName: ["tray", "doc", "paperplane", "archivebox"][row], accessibilityDescription: nil)!)
        let tf = NSTextField(labelWithString: items[row])
        let s = NSStackView(views: [img, tf]); s.spacing = 6; s.translatesAutoresizingMaskIntoConstraints = false
        cell.addSubview(s); cell.textField = tf
        NSLayoutConstraint.activate([s.leadingAnchor.constraint(equalTo: cell.leadingAnchor, constant: 2), s.centerYAnchor.constraint(equalTo: cell.centerYAnchor)])
        return cell
    }
}
let ds = DS(); outline.dataSource = ds; outline.delegate = ds
let scroll = NSScrollView(); scroll.documentView = outline; scroll.drawsBackground = false
scroll.translatesAutoresizingMaskIntoConstraints = false

let content = NSView()
win.contentView = content
content.addSubview(scroll); content.addSubview(stack)
NSLayoutConstraint.activate([
    scroll.leadingAnchor.constraint(equalTo: content.leadingAnchor, constant: 8),
    scroll.topAnchor.constraint(equalTo: content.topAnchor, constant: 52),
    scroll.widthAnchor.constraint(equalToConstant: 200), scroll.heightAnchor.constraint(equalToConstant: 200),
    stack.leadingAnchor.constraint(equalTo: content.leadingAnchor, constant: 240),
    stack.topAnchor.constraint(equalTo: content.topAnchor, constant: 52),
])
outline.selectRowIndexes([0], byExtendingSelection: false)
win.makeKeyAndOrderFront(nil)
app.activate(ignoringOtherApps: true)
DispatchQueue.main.asyncAfter(deadline: .now() + 2) {
    win.makeFirstResponder(nil)
    for (n, v) in [("push", push), ("default", def), ("large", large), ("search", search), ("field", field), ("checkbox", on), ("segmented", seg), ("popup", pop), ("switch", sw), ("switchMini", swMini), ("radio", radio)] as [(String, NSView)] { report(n, v) }
    print("rowHeight", outline.rowHeight, "rect0", outline.rect(ofRow: 0))
}
// A context menu as a mail row's, open while the screenshot is taken.
DispatchQueue.main.asyncAfter(deadline: .now() + 3) {
    let menu = NSMenu()
    for t in ["回复", "全部回复", "转发", "", "归档", "删除", "移动到"] {
        menu.addItem(t.isEmpty ? .separator() : NSMenuItem(title: t, action: #selector(NSText.selectAll(_:)), keyEquivalent: ""))
    }
    menu.popUp(positioning: nil, at: NSPoint(x: 560, y: 380), in: content)
}
DispatchQueue.main.asyncAfter(deadline: .now() + 12) { app.terminate(nil) }
app.run()
