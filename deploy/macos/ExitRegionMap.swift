import SwiftUI

/// Project the same Natural Earth paths and regional anchors as the traffic
/// layer. Only the labels move to make room for neighbouring East Asian exits.
struct ExitRegionLayout {
    struct Marker: Identifiable {
        let region: ExitMapIndex.Region
        let point: CGPoint
        let caption: CGPoint?
        var id: String { region.id }
    }
    let world: CGRect
    let markers: [Marker]

    init(regions: [ExitMapIndex.Region], size: CGSize) {
        let width = max(1, size.width), height = max(1, size.height)
        let places = regions.compactMap { region -> (ExitMapIndex.Region, CGPoint)? in
            guard let anchor = FlightOrigins.coordinate(for: region.id),
                  let unit = FlightProjection.point(for: anchor, in: CGSize(width: 1, height: 0.5)) else { return nil }
            return (region, unit)
        }.sorted { $0.1.y < $1.1.y }
        let xs = places.map { $0.1.x }, ys = places.map { $0.1.y }
        let left = xs.min() ?? 0, right = xs.max() ?? 1
        let top = ys.min() ?? 0, bottom = ys.max() ?? 0.5
        let fitX = max(1, width - 144) / max(0.01, right - left)
        let fitY = max(1, height - 72) / max(0.01, bottom - top)
        let scale = max(1, min(width * 2.15, fitX, fitY))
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
            let sign: CGFloat = point.x > width / 2 ? 1 : -1
            for dy: CGFloat in [0, -24, 24, -45, 45, -70, 70, -96, 96] {
                for dx in [57 * sign, -57 * sign, 96 * sign, -96 * sign] {
                    let label = CGPoint(x: point.x + dx, y: point.y + dy)
                    let box = CGRect(x: label.x - 40, y: label.y - 15, width: 80, height: 30)
                    if bounds.contains(box) && !reserved.contains(where: { $0.intersects(box) }) {
                        reserved.append(box)
                        return Marker(region: item.0, point: point, caption: label)
                    }
                }
            }
            return Marker(region: item.0, point: point, caption: nil)
        }
    }
}

struct ExitRegionMap: View {
    let index: ExitMapIndex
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
                FlightMapCanvas(routes: [], origin: nil, showTargets: false, animated: false, interval: nil,
                                selectedRouteID: nil, focusedRouteID: nil, topReserved: 0, bottomReserved: 0,
                                emptyState: nil, hover: { _, _ in }, select: { _ in })
                    .frame(width: layout.world.width, height: layout.world.height)
                    .position(x: layout.world.midX, y: layout.world.midY)
                    .accessibilityHidden(true).allowsHitTesting(false)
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
                    pin(marker)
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
        .accessibilityElement(children: .contain).accessibilityLabel("Cloudflare 出口地区，数字为独立 IP 数")
    }

    private func isSelected(_ marker: ExitRegionLayout.Marker) -> Bool { index.selection?.location == marker.id }

    private func tint(_ marker: ExitRegionLayout.Marker) -> Color {
        if marker.region.mismatch {
            return scheme == .dark ? FlightAppearancePalette.orange : Color(red: 0.63, green: 0.26, blue: 0.02)
        }
        return DashboardStyle.accent
    }

    private func pin(_ marker: ExitRegionLayout.Marker) -> some View {
        let active = isSelected(marker)
        let color = tint(marker)
        let name = Locale(identifier: "zh_CN").localizedString(forRegionCode: marker.id) ?? marker.id
        let detail = "\(name) · \(marker.region.count) 个出口 IP" + (marker.region.mismatch ? " · CF 与 Google 地区不同" : "")
        let center = marker.caption ?? marker.point
        return Button {
            filter.country = filter.country == marker.id ? nil : marker.id
            filter.selectedIP = nil
        } label: {
            if marker.caption != nil {
                HStack(spacing: 5) {
                    if marker.region.mismatch { Image(systemName: "exclamationmark.triangle.fill").font(.caption2) }
                    Text(marker.id).fontWeight(.bold)
                    Text("\(marker.region.count)").monospacedDigit()
                }
                .font(.callout).lineLimit(1).foregroundColor(active ? surface : color)
                .frame(width: 72, height: 25)
                .background(active ? color : surface, in: RoundedRectangle(cornerRadius: 7))
                .overlay(RoundedRectangle(cornerRadius: 7).strokeBorder(color.opacity(0.85), lineWidth: 1))
                .contentShape(Rectangle())
            } else {
                Color.clear.frame(width: 18, height: 18).contentShape(Rectangle())
            }
        }
        .buttonStyle(.plain).help(detail + "，点击筛选，再次点击还原")
        .accessibilityLabel(detail).accessibilityValue(filter.country == marker.id ? "已筛选" : "未筛选")
        .position(center)
    }
}
