import SwiftUI

struct FlightMatchHistory: Decodable, Hashable, Sendable {
    let enabled: Bool
    let pageSize: Int
    let total: Int
    let connections: Int
    let downloadBytes: Int64
    let uploadBytes: Int64
    let items: [Item]?

    var bytes: Int64 { FlightMapData.addBytes(downloadBytes, uploadBytes) }

    struct Item: Decodable, Hashable, Sendable {
        let destination: String
        let resolved: String?
        let application: String?
        let process: String?
        let network: String?
        let first: Date
        let last: Date
        let connections: Int
        let downloadBytes: Int64
        let uploadBytes: Int64

        var bytes: Int64 { FlightMapData.addBytes(downloadBytes, uploadBytes) }
        var target: String { destination.isEmpty ? "目标未知" : destination }
        var owner: String { application ?? process ?? "进程未知" }
        var source: String { [owner, network].compactMap { $0 }.joined(separator: " · ") }
    }
}

/// Only a pinned historical route mounts this reader. It has its own lifetime
/// so reading local targets never waits for managed-group/controller evidence.
struct FlightMatchPanel: View {
    let source: FlightEvidenceSource
    let horizon: FlightHorizon
    let route: FlightRoute
    let refresh: Int

    @StateObject private var controller = FlightEvidenceController()
    @State private var page = 0

    private var request: FlightEvidenceRequest {
        FlightEvidenceRequest(source: source, horizon: horizon, group: nil, matchKey: route.matchKey, matchPage: page)
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 7) {
            Divider()
            let history = controller.context(for: request)?.matchHistory
            HStack(spacing: 5) {
                Text("MATCH 兜底").font(.caption.weight(.semibold))
                Text("· 仅近 7 天").font(.caption2).flightSecondaryText()
                Spacer(minLength: 2)
                if let history, history.total > 0 {
                    Text(FlightMapFormat.bytes(history.bytes))
                        .font(.caption.monospacedDigit().weight(.semibold)).foregroundColor(FlightMapStyle.cyan)
                }
            }
            if route.matchKey == nil || history?.enabled == false {
                disabled
            } else if let history {
                results(history)
            } else if controller.error != nil || controller.context(for: request) != nil {
                Text("无法读取 MATCH 明细，请刷新重试。").font(.caption).foregroundColor(.orange)
            } else {
                Text("正在读取本机记录…").font(.caption).flightSecondaryText()
            }
        }
        .onAppear { load() }
        .onChange(of: request) { _ in load() }
        .onChange(of: refresh) { _ in load(force: true) }
        .onChange(of: route.observedAt) { _ in load(force: true) }
        .onDisappear { controller.cancel() }
    }

    private func load(force: Bool = false) {
        guard horizon != .live, route.matchKey != nil else { return }
        if force { controller.invalidate([request]) }
        controller.load(request)
    }

    private var disabled: some View {
        DisclosureGroup {
            Text("在 guard 配置的 flight_map 下开启以下两项，重启守护进程后开始记录。已汇总的旧连接无法补录。")
                .fixedSize(horizontal: false, vertical: true)
            Text(verbatim: "record_history: true\nrecord_match_details: true")
                .font(.caption.monospaced()).textSelection(.enabled)
        } label: {
            Text("未开启应用与目标记录").flightSecondaryText()
        }.font(.caption)
    }

    @ViewBuilder private func results(_ history: FlightMatchHistory) -> some View {
        if history.total == 0 {
            Text("这段航线暂无 MATCH 明细。只展示开启后采到的兜底连接，早期汇总无法还原。")
                .font(.caption).flightSecondaryText().fixedSize(horizontal: false, vertical: true)
            if page > 0 { Button("回到第一页") { page = 0 }.controlSize(.small) }
        } else {
            HStack(spacing: 5) {
                Text("\(history.total) 项 · 新增 \(history.connections) 条连接")
                    .font(.caption2.monospacedDigit()).flightSecondaryText()
                Spacer(minLength: 2)
                if history.pageSize > 0, history.total > history.pageSize {
                    let pages = 1 + (history.total - 1) / history.pageSize
                    Button { page -= 1 } label: { Image(systemName: "chevron.left") }
                        .disabled(page == 0).accessibilityLabel("上一页 MATCH 明细")
                    Text("\(page + 1)/\(pages)").font(.caption2.monospacedDigit())
                    Button { page += 1 } label: { Image(systemName: "chevron.right") }
                        .disabled(page + 1 >= pages).accessibilityLabel("下一页 MATCH 明细")
                }
            }.buttonStyle(.borderless)
            ForEach(history.items ?? [], id: \.self) { item in
                FlightMatchRow(item: item)
            }
        }
    }
}

private struct FlightMatchRow: View {
    let item: FlightMatchHistory.Item

    var body: some View {
        DisclosureGroup {
            VStack(alignment: .leading, spacing: 4) {
                Text(verbatim: item.target).font(.caption.monospaced())
                if let ip = item.resolved { Text(verbatim: "目标 IP  \(ip)").foregroundColor(FlightMapStyle.cyan) }
                Text(verbatim: item.source)
                if let process = item.process, process != item.owner {
                    Text(verbatim: "进程  \(process)")
                }
                Text("↓ \(FlightMapFormat.bytes(item.downloadBytes))    ↑ \(FlightMapFormat.bytes(item.uploadBytes))")
                Text("首次 \(stamp(item.first))   最近 \(stamp(item.last))").flightSecondaryText()
            }
            .font(.caption).fixedSize(horizontal: false, vertical: true).textSelection(.enabled)
            .frame(maxWidth: .infinity, alignment: .leading).padding(.vertical, 4)
        } label: {
            VStack(alignment: .leading, spacing: 2) {
                HStack(alignment: .firstTextBaseline, spacing: 5) {
                    Text(verbatim: item.target).font(.callout.weight(.medium)).lineLimit(1).truncationMode(.middle)
                    Spacer(minLength: 0)
                    Text(FlightMapFormat.bytes(item.bytes)).font(.caption.monospacedDigit()).fixedSize()
                }
                HStack(spacing: 4) {
                    Text(verbatim: item.source).lineLimit(1).truncationMode(.middle)
                    Spacer(minLength: 0)
                    Text("新增 \(item.connections) · \(stamp(item.last))").monospacedDigit().fixedSize()
                }.font(.caption2).flightSecondaryText()
            }.help([item.target, item.resolved, item.source].compactMap { $0 }.joined(separator: "\n"))
        }.privacySensitive()
    }

    private func stamp(_ date: Date) -> String {
        date.formatted(.dateTime.month(.defaultDigits).day().hour(.twoDigits(amPM: .omitted)).minute())
    }
}
