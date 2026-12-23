import SwiftUI

private struct FlightGlass: ViewModifier {
    let radius: CGFloat
    @Environment(\.accessibilityReduceTransparency) private var reduceTransparency
    @Environment(\.flightUsesDracula) private var usesDracula

    func body(content: Content) -> some View {
        let shape = RoundedRectangle(cornerRadius: radius, style: .continuous)
        content
            .background {
                if usesDracula {
                    shape.fill(FlightAppearancePalette.surface.opacity(reduceTransparency ? 1 : 0.92))
                } else if reduceTransparency {
                    shape.fill(Color(nsColor: .controlBackgroundColor))
                } else {
                    shape.fill(.thinMaterial).opacity(0.91)
                }
            }
            .overlay(shape.strokeBorder(usesDracula ? FlightAppearancePalette.comment.opacity(0.72)
                                                    : Color.primary.opacity(0.15),
                                        lineWidth: 0.65).allowsHitTesting(false))
            .shadow(color: .black.opacity(0.16), radius: 7, y: 2)
    }
}

extension View {
    func flightGlass(_ radius: CGFloat) -> some View { modifier(FlightGlass(radius: radius)) }
}

private struct FlightContentHeight: PreferenceKey {
    static let defaultValue: CGFloat = 0
    static func reduce(value: inout CGFloat, nextValue: () -> CGFloat) { value = max(value, nextValue()) }
}

/// A short result leaves the map visible. Longer content scrolls within the
/// height the map offers, including when an evidence section is expanded.
struct FlightInspectorScroll<Content: View>: View {
    var limit: CGFloat = .infinity
    @ViewBuilder let content: () -> Content
    @SwiftUI.State private var height: CGFloat?

    var body: some View {
        ScrollView {
            content().background(GeometryReader { size in
                Color.clear.preference(key: FlightContentHeight.self, value: size.size.height)
            })
        }
        .frame(maxHeight: min(height ?? limit, limit))
        .onPreferenceChange(FlightContentHeight.self) { measured in
            if measured > 0 { height = ceil(measured) }
        }
    }
}

struct FlightFocusOverlay: View {
    let route: FlightRoute
    let detail: FlightFocusDetail?
    let interval: Double?
    let live: Bool
    let point: CGPoint?
    let available: CGSize
    let top: CGFloat
    let trailing: CGFloat
    let close: (() -> Void)?
    let evidenceSource: FlightEvidenceSource?
    let horizon: FlightHorizon
    let fullActivity: FlightActivity?
    let evidenceRefreshRevision: Int
    let requestAction: ((String) -> Void)?

    init(route: FlightRoute, detail: FlightFocusDetail?, interval: Double?, live: Bool, point: CGPoint?,
         available: CGSize, top: CGFloat, trailing: CGFloat, close: (() -> Void)?,
         evidenceSource: FlightEvidenceSource? = nil, horizon: FlightHorizon = .live,
         fullActivity: FlightActivity? = nil, evidenceRefreshRevision: Int = 0,
         requestAction: ((String) -> Void)? = nil) {
        self.route = route
        self.detail = detail
        self.interval = interval
        self.live = live
        self.point = point
        self.available = available
        self.top = top
        self.trailing = trailing
        self.close = close
        self.evidenceSource = evidenceSource
        self.horizon = horizon
        self.fullActivity = fullActivity
        self.evidenceRefreshRevision = evidenceRefreshRevision
        self.requestAction = requestAction
    }

    var body: some View {
        let width = min(350, max(160, available.width - trailing - 24))
        let ceiling = max(90, available.height - top - 18)
        let anchor = point ?? CGPoint(x: trailing > 0 ? available.width - trailing : available.width * 0.5,
                                      y: available.height - 12)
        let left = anchor.x + width + 26 <= available.width - trailing ? anchor.x + 17 : anchor.x - width - 17
        let x = max(12, min(left, available.width - trailing - width - 12))
        return Color.clear.frame(width: available.width, height: available.height)
            .allowsHitTesting(false)
            .overlay(alignment: .topLeading) {
                card(width: width, ceiling: ceiling)
                    .alignmentGuide(.leading) { _ in -x }
                    .alignmentGuide(.top) { size in
                        -min(max(top + 2, anchor.y + 12), max(4, available.height - size.height - 12))
                    }
            }
    }

    private func card(width: CGFloat, ceiling: CGFloat) -> some View {
        Group {
            if close != nil {
                FlightInspectorScroll(limit: ceiling) {
                    cardContents(ceiling: ceiling).padding(13).frame(width: width, alignment: .leading)
                }
                .frame(width: width)
            } else {
                cardContents(ceiling: ceiling).padding(13).frame(width: width, alignment: .leading)
                    .fixedSize(horizontal: false, vertical: true)
            }
        }
        .flightGlass(12)
        .accessibilityElement(children: .contain).accessibilityLabel("线路详情")
        .allowsHitTesting(close != nil)
    }

    private func cardContents(ceiling: CGFloat) -> some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack(alignment: .top, spacing: 8) {
                Text(route.mapTitle).font(.callout.weight(.semibold)).lineLimit(2)
                Spacer(minLength: 2)
                if let close {
                    Button(action: close) { Image(systemName: "xmark").frame(width: 17, height: 17) }
                        .buttonStyle(.plain).keyboardShortcut(.cancelAction).accessibilityLabel("收起线路详情")
                }
            }
            if let rules = detail?.rules, !rules.isEmpty {
                Text(verbatim: rules.prefix(2).joined(separator: "  /  ") + (rules.count > 2 ? "  +\(rules.count - 2)" : ""))
                    .font(.caption).flightSecondaryText().lineLimit(1).help(rules.joined(separator: "、"))
            }
            if let observation = route.observedExit, live && (close != nil || ceiling > 195) {
                FlightExitLabel(observation: observation)
            }
            if let front = route.configuredFront {
                Text(verbatim: "配置前置 · \(front)").font(.caption).flightSecondaryText()
            }
            if let interval {
                HStack(spacing: 18) {
                    Text("↓ \(FlightMapFormat.rate(route.recent?.down ?? 0, seconds: interval))")
                    Text("↑ \(FlightMapFormat.rate(route.recent?.up ?? 0, seconds: interval))")
                }.font(.system(.body, design: .rounded).weight(.semibold)).monospacedDigit()
            }
            Text("\(route.activeConnections) 条\(live ? "活跃连接" : "观测")  ·  累计 \(FlightMapFormat.bytes(route.bytes))")
                .font(.caption.monospacedDigit()).flightSecondaryText()
            if close == nil, let hosts = detail?.hosts, !hosts.isEmpty, let interval, ceiling >= 160 {
                Divider()
                HStack {
                    Text("活跃目标")
                    Spacer()
                    Text("合计速率")
                }.font(.caption2.weight(.medium)).flightSecondaryText()
                ForEach(hosts.prefix(ceiling < 235 ? 1 : 3)) { host in
                    HStack(alignment: .top, spacing: 8) {
                        VStack(alignment: .leading, spacing: 2) {
                            Text(verbatim: host.id).font(.callout).lineLimit(1).truncationMode(.middle)
                            let network = host.busiest.network ?? ""
                            Text(verbatim: host.count == 1 ? network : "\(host.count) 条 · 最快 \(network) \(FlightMapFormat.rate(host.busiest.recent.total, seconds: interval))")
                                .font(.caption2).flightSecondaryText()
                        }
                        Spacer(minLength: 4)
                        Text(FlightMapFormat.rate(host.recent.total, seconds: interval))
                            .font(.caption.monospacedDigit()).lineLimit(1)
                    }
                }
            }
            if close != nil, let evidenceSource {
                FlightPinnedEvidence(route: route, detail: detail, interval: interval, source: evidenceSource,
                                     horizon: horizon, fullActivity: fullActivity,
                                     evidenceRefreshRevision: evidenceRefreshRevision, requestAction: requestAction)
            } else if close != nil, let hosts = detail?.hosts, !hosts.isEmpty, let interval {
                Divider()
                ForEach(hosts.prefix(3)) { host in
                    HStack {
                        Text(verbatim: host.id).lineLimit(1).truncationMode(.middle)
                        Spacer(minLength: 4)
                        Text(FlightMapFormat.rate(host.recent.total, seconds: interval)).monospacedDigit()
                    }
                    .font(.caption)
                }
            }
        }
    }
}
