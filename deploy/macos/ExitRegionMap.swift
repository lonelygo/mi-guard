import SwiftUI

/// Coordinates never move to avoid collisions. Only the labels and leaders do.
struct ExitRegionLayout {
    struct Marker: Identifiable {
        let region: ExitMapIndex.Region
        let point: CGPoint
        let caption: CGPoint?
        let size: CGSize
        var id: String { region.id }
        var labelRect: CGRect? {
            caption.map { CGRect(x: $0.x - size.width / 2, y: $0.y - size.height / 2, width: size.width, height: size.height) }
        }
    }
    let world: CGRect
    let markers: [Marker]
    let usDetail: Bool

    init(regions: [ExitMapIndex.Region], size: CGSize) {
        let width = max(1, size.width), height = max(1, size.height)
        let detail = regions.allSatisfy { $0.country == "US" } && regions.contains { $0.city != nil }
        usDetail = detail
        let places = regions.compactMap { region -> (ExitMapIndex.Region, CGPoint)? in
            guard let anchor = region.coordinate,
                  let unit = FlightProjection.point(for: anchor, in: CGSize(width: 1, height: 0.5)) else { return nil }
            return (region, unit)
        }.sorted { $0.1.y == $1.1.y ? $0.0.id < $1.0.id : $0.1.y < $1.1.y }
        let xs = places.map { $0.1.x }, ys = places.map { $0.1.y }
        let left = xs.min() ?? 0, right = xs.max() ?? 1
        let top = ys.min() ?? 0, bottom = ys.max() ?? 0.5
        let fitX = max(1, width - (detail ? 180 : 144)) / max(0.01, right - left)
        let fitY = max(1, height - min(height * 0.35, detail ? 96 : 72)) / max(0.01, bottom - top)
        let cap = detail ? min(width * 11, height * 30) : width * 2.15
        let scale = max(1, min(cap, fitX, fitY))
        func origin(_ span: CGFloat, _ extent: CGFloat, _ center: CGFloat) -> CGFloat {
            if span >= extent { return (span - extent) / 2 }
            return min(0, max(span - extent, span / 2 - center * scale))
        }
        let rect = CGRect(x: origin(width, scale, (left + right) / 2),
                          y: origin(height, scale / 2, (top + bottom) / 2), width: scale, height: scale / 2)
        world = rect
        let points = places.map { CGPoint(x: rect.minX + scale * $0.1.x, y: rect.minY + scale * $0.1.y) }
        var reserved = points.map { CGRect(x: $0.x - 9, y: $0.y - 9, width: 18, height: 18) }
        let bounds = CGRect(origin: .zero, size: size).insetBy(dx: 4, dy: 4)
        markers = zip(places, points).map { item, point in
            let region = item.0
            // Close, nearly horizontal pairs should point away from each
            // other. Otherwise the two leaders can run through both dots.
            let neighbor = points.filter { other in
                other != point && abs(other.y - point.y) < 17 && abs(other.x - point.x) < 90
            }.min { abs($0.x - point.x) < abs($1.x - point.x) }
            let sign: CGFloat = point.x > (neighbor?.x ?? width / 2) ? 1 : -1
            let labelSize = region.city == nil ? CGSize(width: 72, height: 25) :
                detail ? CGSize(width: 158, height: 43) : CGSize(width: 116, height: 25)
            let half = labelSize.width / 2, gap = labelSize.height + 6
            let distance = half + (detail ? 24 : 17)
            for dy: CGFloat in [0, -gap, gap, -2 * gap, 2 * gap, -3 * gap, 3 * gap, -4 * gap, 4 * gap] {
                let offsets: [CGFloat] = [distance, -distance, distance + 46, -distance - 46, 0, distance + 92, -distance - 92]
                for offset in offsets {
                    let dx = offset * sign
                    let label = CGPoint(x: point.x + dx, y: point.y + dy)
                    let box = CGRect(x: label.x - half, y: label.y - labelSize.height / 2,
                                     width: labelSize.width, height: labelSize.height).insetBy(dx: -3, dy: -2)
                    if bounds.contains(box) && !reserved.contains(where: { $0.intersects(box) }) {
                        reserved.append(box)
                        return Marker(region: region, point: point, caption: label, size: labelSize)
                    }
                }
            }
            return Marker(region: region, point: point, caption: nil, size: labelSize)
        }
    }
}

struct ExitRegionMap: View {
    let index: ExitMapIndex
    @StateObject private var sceneCache = FlightSceneCache()
    @Binding var filter: ExitMapFilter
    @Environment(\.flightUsesDracula) private var dracula
    @Environment(\.colorScheme) private var scheme

    private var surface: Color { dracula ? FlightAppearancePalette.background : Color(nsColor: .windowBackgroundColor) }
    private var muted: Color { dracula ? FlightAppearancePalette.comment : .secondary }

    var body: some View {
        GeometryReader { geo in
            let layout = ExitRegionLayout(regions: index.regions, size: geo.size)
            ZStack(alignment: .topLeading) {
                surface
                if layout.usDetail {
                    ExitUSBackdrop(layout: layout, selected: index.selection?.city)
                        .accessibilityHidden(true).allowsHitTesting(false)
                } else {
                    let scene = sceneCache.scene(.init(routes: [], origin: nil, showTargets: false, live: false,
                                                       interval: nil, size: layout.world.size, top: 0, bottom: 0))
                    FlightMapCanvas(scene: scene, animated: false, interval: nil,
                                    selectedRouteID: nil, focusedRouteID: nil, topReserved: 0, bottomReserved: 0,
                                    emptyState: nil, hover: { _, _ in }, select: { _ in })
                        .frame(width: layout.world.width, height: layout.world.height)
                        .position(x: layout.world.midX, y: layout.world.midY)
                        .accessibilityHidden(true).allowsHitTesting(false)
                }
                Canvas { context, _ in
                    for marker in layout.markers {
                        let color = tint(marker)
                        if let label = marker.caption {
                            var path = Path()
                            path.move(to: marker.point)
                            path.addLine(to: label)
                            context.stroke(path, with: .color(color.opacity(0.9)), lineWidth: 1)
                        }
                        let p = marker.point
                        let halo = Path(ellipseIn: CGRect(x: p.x - 7, y: p.y - 7, width: 14, height: 14))
                        context.fill(halo, with: .color(color.opacity(0.22)))
                        if isSelected(marker) { context.stroke(halo, with: .color(color), lineWidth: 1) }
                        context.fill(Path(ellipseIn: CGRect(x: p.x - 3.3, y: p.y - 3.3, width: 6.6, height: 6.6)), with: .color(color))
                    }
                }.allowsHitTesting(false)
                ForEach(layout.markers) { marker in
                    pin(marker, detail: layout.usDetail)
                }
                if layout.markers.isEmpty {
                    Text(index.addresses.isEmpty ? "没有符合筛选条件的出口" : "缺少可定位的 CF 地区记录")
                        .font(.headline).padding(10).background(surface, in: RoundedRectangle(cornerRadius: 8))
                        .position(x: geo.size.width / 2, y: geo.size.height / 2)
                }
            }
            .frame(width: geo.size.width, height: geo.size.height).clipped()
        }
        .clipShape(RoundedRectangle(cornerRadius: 10))
        .overlay(RoundedRectangle(cornerRadius: 10).strokeBorder(muted.opacity(0.5), lineWidth: 0.7))
        .accessibilityElement(children: .contain).accessibilityLabel("出口 IP 分布，美国为估算城市，其余按地区汇总")
    }

    private func isSelected(_ marker: ExitRegionLayout.Marker) -> Bool { index.selection?.markerID == marker.id }

    private func tint(_ marker: ExitRegionLayout.Marker) -> Color {
        if marker.region.mismatch {
            return scheme == .dark ? FlightAppearancePalette.orange : Color(red: 0.63, green: 0.26, blue: 0.02)
        }
        return DashboardStyle.accent
    }

    private func pin(_ marker: ExitRegionLayout.Marker, detail: Bool) -> some View {
        let active = isSelected(marker)
        let color = tint(marker)
        let region = marker.region
        let area = Locale(identifier: "zh_CN").localizedString(forRegionCode: region.country) ?? region.country
        let name = region.city.map { "\($0.title) 附近（IP 估算）" } ?? area
        let summary = "\(name) · \(region.count) 个出口 IP" + (region.mismatch ? " · CF 与 Google 地区不同" : "")
        let address = region.count == 1 ? region.firstIP : nil
        let hint = filter.country == region.country && region.city == nil ? "点击显示所有地区" : "点击查看出口和节点"
        let action = { filter.select(region) }
        return Group {
            if let center = marker.caption {
                Button(action: action) {
                    VStack(spacing: 2) {
                        HStack(spacing: 5) {
                            if region.mismatch { Image(systemName: "exclamationmark.triangle.fill").font(.caption2) }
                            Text(region.city.map { detail ? $0.title : $0.name } ?? region.country)
                                .fontWeight(.semibold).truncationMode(.tail)
                            if !detail || region.city == nil { Text("\(region.count)").monospacedDigit().fixedSize() }
                        }
                        if detail && region.city != nil {
                            Text(address ?? "\(region.count) 个出口 IP").font(.system(.caption, design: .monospaced))
                                .truncationMode(.middle).padding(.horizontal, 4)
                        }
                    }
                    .font(.callout).lineLimit(1).foregroundColor(active ? surface : color)
                    .padding(.horizontal, 5).frame(width: marker.size.width, height: marker.size.height)
                    .background(active ? color : surface, in: RoundedRectangle(cornerRadius: 7))
                    .overlay(RoundedRectangle(cornerRadius: 7).strokeBorder(color.opacity(0.85), lineWidth: 1))
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain).help([summary, address, hint].compactMap { $0 }.joined(separator: "\n"))
                .accessibilityLabel(summary).accessibilityValue(active ? "当前出口" : "查看出口")
                .position(center)
            }
            Button(action: action) {
                Color.clear.frame(width: 18, height: 18).contentShape(Rectangle())
            }
            .buttonStyle(.plain).help(summary).accessibilityLabel(summary)
            .accessibilityHidden(marker.caption != nil).position(marker.point)
        }
    }
}
