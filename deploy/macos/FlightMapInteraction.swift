import AppKit
import SwiftUI

struct FlightMapInteraction: NSViewRepresentable {
    let scene: FlightMapScene
    let preferred: String?
    let hover: (String?, CGPoint?) -> Void
    let select: (String) -> Void

    func makeNSView(context: Context) -> FlightMapTrackingView { FlightMapTrackingView() }

    func updateNSView(_ view: FlightMapTrackingView, context: Context) {
        view.scene = scene
        view.preferred = preferred
        view.hover = hover
        view.select = select
        view.recheckPointer()
    }
}

// NSTrackingArea supports continuous pointer positions on the macOS 12 deployment target.
final class FlightMapTrackingView: NSView {
    var scene: FlightMapScene?
    var preferred: String?
    var hover: (String?, CGPoint?) -> Void = { _, _ in }
    var select: (String) -> Void = { _ in }
    private var area: NSTrackingArea?
    private var lastPoint: CGPoint?
    private var hovered: String?

    override var isFlipped: Bool { true }
    override func updateTrackingAreas() {
        super.updateTrackingAreas()
        if let area { removeTrackingArea(area) }
        let next = NSTrackingArea(rect: .zero, options: [.activeInKeyWindow, .inVisibleRect, .mouseMoved, .mouseEnteredAndExited],
                                  owner: self, userInfo: nil)
        addTrackingArea(next)
        area = next
    }

    override func hitTest(_ point: NSPoint) -> NSView? {
        guard !isHidden, let superview else { return nil }
        let local = convert(point, from: superview)
        return route(at: local) == nil ? nil : self
    }

    func route(at point: CGPoint) -> String? { scene?.route(at: point, preferred: preferred) }

    override func mouseEntered(with event: NSEvent) { track(convert(event.locationInWindow, from: nil)) }
    override func mouseMoved(with event: NSEvent) { track(convert(event.locationInWindow, from: nil)) }
    override func mouseExited(with event: NSEvent) { track(nil) }

    override func mouseDown(with event: NSEvent) {
        let point = convert(event.locationInWindow, from: nil)
        if let id = route(at: point) { select(id) }
    }

    private func track(_ point: CGPoint?) {
        lastPoint = point
        let id = point.flatMap(route(at:))
        guard id != hovered else { return }
        hovered = id
        hover(id, id == nil ? nil : point)
    }

    func recheckPointer() {
        guard let lastPoint, route(at: lastPoint) != hovered else { return }
        // SwiftUI can replace the snapshot under a stationary pointer.
        DispatchQueue.main.async { [weak self] in
            guard let self, let point = self.lastPoint else { return }
            self.track(point)
        }
    }
}
