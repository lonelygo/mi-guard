import AppKit
import SwiftUI

struct FlightSearchField: NSViewRepresentable {
    @Binding var text: String
    let regex: Bool

    func makeNSView(context: Context) -> NSSearchField {
        let field = FlightConnectionFindField()
        field.sendsSearchStringImmediately = true
        field.sendsWholeSearchString = false
        field.maximumRecents = 0
        field.target = context.coordinator
        field.action = #selector(Coordinator.edited(_:))
        field.setAccessibilityLabel("搜索实时连接")
        field.setContentHuggingPriority(.defaultLow, for: .horizontal)
        return field
    }

    func updateNSView(_ field: NSSearchField, context: Context) {
        context.coordinator.text = $text
        let composing = (field.currentEditor() as? NSTextView)?.hasMarkedText() == true
        if !composing && field.stringValue != text { field.stringValue = text }
        field.placeholderString = regex ? "搜索实时连接（正则表达式）" : "搜索应用、目标、接入或出口 IP、规则或链路"
        field.toolTip = "查找实时连接（⌘F）。支持应用、进程、目标、端口、代理接入和观测出口的 IP 或地区、协议、规则和节点名。"
    }

    func makeCoordinator() -> Coordinator { Coordinator(text: $text) }

    final class Coordinator: NSObject {
        var text: Binding<String>

        init(text: Binding<String>) { self.text = text }

        @objc func edited(_ sender: NSSearchField) {
            if text.wrappedValue != sender.stringValue { text.wrappedValue = sender.stringValue }
        }
    }
}

/// The Edit menu targets the search field only while its live map is on screen.
final class FlightConnectionFindField: NSSearchField {
    static func visible(in view: NSView?) -> FlightConnectionFindField? {
        guard let view, !view.isHidden else { return nil }
        if let field = view as? FlightConnectionFindField { return field }
        for child in view.subviews {
            if let field = visible(in: child) { return field }
        }
        return nil
    }
}

struct FlightFilterRequest: Equatable {
    struct Scope: Equatable {
        let text: String
        let regex: Bool
        let matchOnly: Bool
        let since: Date?
        let online: Bool
    }

    let frame: FlightMapData
    let query: FlightConnectionSearchQuery
    let matchOnly: Bool

    var scope: Scope {
        Scope(text: query.text, regex: query.usesRegularExpression, matchOnly: matchOnly,
              since: frame.activity?.since, online: frame.online)
    }

    static func == (lhs: Self, rhs: Self) -> Bool {
        lhs.scope == rhs.scope && lhs.frame == rhs.frame
    }
}
