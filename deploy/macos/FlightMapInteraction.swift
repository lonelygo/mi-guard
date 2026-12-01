import AppKit
import SwiftUI

struct FlightMapInteraction: NSViewRepresentable {
    let scene: FlightMapScene
    let preferred: String?
    var viewport: Binding<FlightViewport> = .constant(.identity)
    let hover: (String?, CGPoint?) -> Void
    let select: (String) -> Void

    func makeNSView(context: Context) -> FlightMapTrackingView { FlightMapTrackingView() }

    func updateNSView(_ view: FlightMapTrackingView, context: Context) {
        view.scene = scene
        view.preferred = preferred
        view.viewport = viewport.wrappedValue
        view.viewportChanged = { viewport.wrappedValue = $0 }
        view.hover = hover
        view.select = select
        view.recheckPointer()
    }
}

// NSTrackingArea supports continuous pointer positions on the macOS 12 deployment target.
final class FlightMapTrackingView: NSView {
    var scene: FlightMapScene?
    var preferred: String?
    var viewport = FlightViewport.identity
    var viewportChanged: (FlightViewport) -> Void = { _ in }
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
        guard let scene else { return nil }
        return scene.rect.contains(local) ? self : nil
    }

    func route(at point: CGPoint) -> String? {
        guard let scene, scene.rect.contains(point) else { return nil }
        return scene.route(at: viewport.scenePoint(from: point, in: scene.rect), preferred: preferred)
    }

    override func mouseEntered(with event: NSEvent) { track(convert(event.locationInWindow, from: nil)) }
    override func mouseMoved(with event: NSEvent) { track(convert(event.locationInWindow, from: nil)) }
    override func mouseExited(with event: NSEvent) { track(nil) }

    override func mouseDown(with event: NSEvent) {
        let point = convert(event.locationInWindow, from: nil)
        if let id = route(at: point) { select(id) }
    }

    override func magnify(with event: NSEvent) {
        guard let scene else { return }
        let anchor = convert(event.locationInWindow, from: nil)
        guard scene.rect.contains(anchor) else { return super.magnify(with: event) }
        var next = viewport
        next.zoom(by: exp(event.magnification), around: anchor, in: scene.rect)
        setViewport(next)
    }

    override func scrollWheel(with event: NSEvent) {
        guard let scene, viewport.scale > 1 else { return super.scrollWheel(with: event) }
        let point = convert(event.locationInWindow, from: nil)
        guard scene.rect.contains(point) else { return super.scrollWheel(with: event) }
        let multiplier: CGFloat = event.hasPreciseScrollingDeltas ? 1 : 8
        var next = viewport
        next.pan(by: CGSize(width: event.scrollingDeltaX * multiplier,
                            height: event.scrollingDeltaY * multiplier), in: scene.rect)
        setViewport(next)
    }

    override func smartMagnify(with event: NSEvent) {
        guard let scene else { return }
        if viewport.isIdentity {
            var next = viewport
            next.zoom(by: 2, around: convert(event.locationInWindow, from: nil), in: scene.rect)
            setViewport(next)
        } else {
            setViewport(.identity)
        }
    }

    private func setViewport(_ next: FlightViewport) {
        guard next != viewport else { return }
        viewport = next
        viewportChanged(next)
        recheckPointer()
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
