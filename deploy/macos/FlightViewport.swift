import CoreGraphics

struct FlightViewport: Equatable {
    static let identity = FlightViewport()
    static let scaleRange: ClosedRange<CGFloat> = 1...5

    private(set) var scale: CGFloat = 1
    private(set) var translation: CGSize = .zero

    init() {}

    var isIdentity: Bool {
        abs(scale - 1) < 0.0001 && abs(translation.width) < 0.01 && abs(translation.height) < 0.01
    }

    mutating func reset() { self = .identity }

    mutating func zoom(by factor: CGFloat, around anchor: CGPoint, in bounds: CGRect) {
        guard factor.isFinite, factor > 0, bounds.width > 0, bounds.height > 0 else { return }
        let oldScale = scale
        let nextScale = min(Self.scaleRange.upperBound, max(Self.scaleRange.lowerBound, oldScale * factor))
        guard abs(nextScale - oldScale) > 0.0001 else { return }
        let center = CGPoint(x: bounds.midX, y: bounds.midY)
        let ratio = nextScale / oldScale
        translation = CGSize(
            width: anchor.x - center.x - ratio * (anchor.x - center.x - translation.width),
            height: anchor.y - center.y - ratio * (anchor.y - center.y - translation.height)
        )
        scale = nextScale
        clamp(to: bounds)
    }

    mutating func pan(by delta: CGSize, in bounds: CGRect) {
        guard delta.width.isFinite, delta.height.isFinite, scale > 1 else { return }
        translation.width += delta.width
        translation.height += delta.height
        clamp(to: bounds)
    }

    func transform(in bounds: CGRect) -> CGAffineTransform {
        let current = clamped(to: bounds)
        return CGAffineTransform(
            a: current.scale, b: 0, c: 0, d: current.scale,
            tx: bounds.midX + current.translation.width - current.scale * bounds.midX,
            ty: bounds.midY + current.translation.height - current.scale * bounds.midY
        )
    }

    func screenPoint(from scenePoint: CGPoint, in bounds: CGRect) -> CGPoint {
        scenePoint.applying(transform(in: bounds))
    }

    func scenePoint(from screenPoint: CGPoint, in bounds: CGRect) -> CGPoint {
        screenPoint.applying(transform(in: bounds).inverted())
    }

    private mutating func clamp(to bounds: CGRect) {
        self = clamped(to: bounds)
    }

    private func clamped(to bounds: CGRect) -> FlightViewport {
        let safeScale = scale.isFinite ? min(Self.scaleRange.upperBound, max(Self.scaleRange.lowerBound, scale)) : 1
        let horizontal = max(0, bounds.width * (safeScale - 1) / 2)
        let vertical = max(0, bounds.height * (safeScale - 1) / 2)
        let width = translation.width.isFinite ? min(horizontal, max(-horizontal, translation.width)) : 0
        let height = translation.height.isFinite ? min(vertical, max(-vertical, translation.height)) : 0
        return FlightViewport(scale: safeScale, translation: CGSize(width: width, height: height))
    }

    private init(scale: CGFloat, translation: CGSize) {
        self.scale = scale
        self.translation = translation
    }
}
