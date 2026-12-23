import SwiftUI

struct FlightRoleOverlay: View {
    let scene: FlightMapScene
    let viewport: FlightViewport
    let selectedRouteID: String?
    let focusedRouteID: String?

    @State private var expandedPlaceID: String?
    @State private var rippleState = FlightRippleState()
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.controlActiveState) private var windowActivity

    private var featuredRouteID: String? { focusedRouteID ?? selectedRouteID }
    private var featuredPath: FlightRolePath? {
        featuredRouteID.flatMap { id in scene.rolePaths.first { $0.id == id } }
    }

    var body: some View {
        ZStack {
            if !rippleState.isEmpty, scene.hasLiveSample, !reduceMotion, windowActivity != .inactive {
                TimelineView(.animation(minimumInterval: 1.0 / 30.0)) { _ in
                    RippleLayer(scene: scene, viewport: viewport, starts: rippleState.starts,
                                now: ProcessInfo.processInfo.systemUptime)
                }
                .allowsHitTesting(false)
            }
            ForEach(scene.roleClusters) { cluster in
                if let marker = scene.markers[cluster.id] {
                    let roles = displayedRoles(cluster)
                    if roles.count > 1 {
                        clusterControl(cluster, roles: roles, marker: marker)
                    }
                }
            }
        }
        .clipShape(Rectangle().path(in: scene.rect))
        .onAppear { beginRipple(scene.newlyActivePlaceIDs) }
        .onChange(of: scene.newlyActivePlaceIDs) { beginRipple($0) }
        .onChange(of: scene.hasLiveSample) { if !$0 { cancelRipples() } }
        .onChange(of: reduceMotion) { if $0 { cancelRipples() } }
        .onChange(of: windowActivity) { if $0 == .inactive { cancelRipples() } }
        .onDisappear { cancelRipples() }
        .onChange(of: featuredRouteID) { _ in expandedPlaceID = nil }
        .onChange(of: scene.roleClusters.map(\.id)) { ids in
            if let expandedPlaceID, !ids.contains(expandedPlaceID) { self.expandedPlaceID = nil }
        }
    }

    private func displayedRoles(_ cluster: FlightRoleCluster) -> [FlightMapRole] {
        guard let featuredPath else { return cluster.roles }
        let roles = featuredPath.roles(at: cluster.id)
        return roles.isEmpty ? cluster.roles : roles
    }

    @ViewBuilder private func clusterControl(_ cluster: FlightRoleCluster, roles: [FlightMapRole],
                                             marker: FlightMapScene.Marker) -> some View {
        let anchor = viewport.screenPoint(from: marker.point, in: scene.rect)
        let visible = scene.rect.contains(anchor)
        let expanded = expandedPlaceID == cluster.id
        let verticalOffset: CGFloat = anchor.y < scene.rect.midY ? 25 : -25
        let collapsedPoint = calloutPoint(anchor: anchor, size: CGSize(width: 74, height: 24),
                                          verticalOffset: verticalOffset)
        let highlighted = featuredRouteID == nil || cluster.routeIDs.contains(featuredRouteID ?? "")
        let tint = roleColor(roles.contains(.exit) ? .entryToExit : roles.last?.legKind ?? marker.kind)
        Group {
            if visible, expanded {
                let panelSize = CGSize(width: 134, height: CGFloat(35 + 20 * roles.count))
                let panelPoint = calloutPoint(anchor: anchor, size: panelSize, verticalOffset: 0)
                RolePanelLeader(anchor: anchor, panel: panelPoint, panelSize: panelSize,
                                tint: tint)
                    .allowsHitTesting(false)
                Button {
                    expandedPlaceID = nil
                } label: {
                    VStack(alignment: .leading, spacing: 5) {
                        HStack(spacing: 6) {
                            Text(cluster.place.displayName).lineLimit(1)
                            Spacer(minLength: 4)
                            Image(systemName: "chevron.compact.left")
                        }
                        .font(.caption2.weight(.semibold))
                        ForEach(Array(roles.enumerated()), id: \.element) { index, role in
                            HStack(spacing: 6) {
                                Text("\(index + 1)").monospacedDigit().foregroundColor(roleColor(role.legKind))
                                Text(role.title).lineLimit(1)
                            }
                            .font(.caption2.weight(.medium))
                        }
                    }
                    .padding(.horizontal, 9).padding(.vertical, 7)
                    .frame(width: panelSize.width, height: panelSize.height, alignment: .topLeading)
                    .background(.regularMaterial, in: RoundedRectangle(cornerRadius: 9))
                    .overlay(RoundedRectangle(cornerRadius: 9)
                        .strokeBorder(tint.opacity(0.7), lineWidth: 1))
                }
                .buttonStyle(.plain)
                .position(panelPoint)
                .accessibilityLabel(roleAccessibilityLabel(cluster, roles: roles))
                .accessibilityHint("收起角色顺序")
            } else if visible {
                Button {
                    expandedPlaceID = cluster.id
                } label: {
                    Text("\(roles.count) 个角色")
                        .font(.caption2.weight(.semibold)).monospacedDigit()
                        .padding(.horizontal, 7).padding(.vertical, 4)
                        .background(.regularMaterial, in: Capsule())
                        .overlay(Capsule().strokeBorder(tint.opacity(0.7), lineWidth: 1))
                }
                .buttonStyle(.plain)
                .position(collapsedPoint)
                .accessibilityLabel(roleAccessibilityLabel(cluster, roles: roles))
                .accessibilityHint("展开角色顺序")
            } else {
                EmptyView().accessibilityHidden(true)
            }
        }
        .opacity(highlighted ? 1 : 0.38)
    }

    private func beginRipple(_ ids: Set<String>) {
        guard scene.hasLiveSample, !reduceMotion, windowActivity != .inactive else {
            cancelRipples()
            return
        }
        guard !ids.isEmpty else { return }
        let now = ProcessInfo.processInfo.systemUptime
        for (id, start) in rippleState.begin(ids, at: now) {
            DispatchQueue.main.asyncAfter(deadline: .now() + 1.5) {
                rippleState.remove(id, ifStartedAt: start)
            }
        }
    }

    private func cancelRipples() {
        rippleState.cancel()
    }

    private func calloutPoint(anchor: CGPoint, size: CGSize, verticalOffset: CGFloat) -> CGPoint {
        let gap: CGFloat = 12
        let fitsRight = anchor.x + gap + size.width <= scene.rect.maxX
        let x = fitsRight ? anchor.x + gap + size.width / 2 : anchor.x - gap - size.width / 2
        return CGPoint(x: min(max(scene.rect.minX + size.width / 2, x), scene.rect.maxX - size.width / 2),
                       y: min(max(scene.rect.minY + size.height / 2, anchor.y + verticalOffset),
                              scene.rect.maxY - size.height / 2))
    }

    private func roleAccessibilityLabel(_ cluster: FlightRoleCluster, roles: [FlightMapRole]) -> String {
        let sequence = roles.enumerated().map { "\($0.offset + 1) · \($0.element.title)" }.joined(separator: "、")
        return "\(cluster.place.displayName)有\(roles.count)个地理角色：\(sequence)"
    }

    private func roleColor(_ kind: FlightLegKind) -> Color {
        switch kind {
        case .originToEntry: return FlightMapStyle.cyan
        case .entryToExit: return FlightMapStyle.teal
        case .exitToTarget: return FlightMapStyle.violet
        }
    }
}

private struct RolePanelLeader: View {
    let anchor: CGPoint
    let panel: CGPoint
    let panelSize: CGSize
    let tint: Color
    var body: some View {
        Canvas { context, _ in
            let endX = panel.x < anchor.x ? panel.x + panelSize.width / 2 : panel.x - panelSize.width / 2
            var path = Path()
            path.move(to: anchor)
            path.addLine(to: CGPoint(x: endX, y: panel.y))
            context.stroke(path, with: .color(tint.opacity(0.72)),
                           style: StrokeStyle(lineWidth: 1.2, lineCap: .round, dash: [2, 3]))
        }
    }
}

private struct RippleLayer: View {
    let scene: FlightMapScene
    let viewport: FlightViewport
    let starts: [String: TimeInterval]
    let now: TimeInterval

    var body: some View {
        Canvas { context, _ in
            context.clip(to: Path(scene.rect))
            for (id, start) in starts {
                guard let marker = scene.markers[id] else { continue }
                let point = viewport.screenPoint(from: marker.point, in: scene.rect)
                guard scene.rect.contains(point) else { continue }
                let progress = min(1, max(0, (now - start) / 1.5))
                let radius = CGFloat(7 + 25 * progress)
                let area = CGRect(x: point.x - radius, y: point.y - radius,
                                  width: 2 * radius, height: 2 * radius)
                context.stroke(Path(ellipseIn: area), with: .color(tint(marker.kind).opacity(0.42 * (1 - progress))),
                               style: StrokeStyle(lineWidth: 1.5, lineCap: .round))
            }
        }
        .accessibilityHidden(true)
    }

    private func tint(_ kind: FlightLegKind) -> Color {
        switch kind {
        case .originToEntry: return FlightMapStyle.cyan
        case .entryToExit: return FlightMapStyle.teal
        case .exitToTarget: return FlightMapStyle.violet
        }
    }
}
