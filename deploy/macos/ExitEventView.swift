import SwiftUI

struct ExitEventView: View {
    let changes: [ExitMapReport.Change]
    let focus: String?
    let loading: Bool
    let locate: (ExitMapReport.Change) -> Void
    @SwiftUI.State private var selected: String?

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            HStack {
                Label("出口 IP 变更", systemImage: "clock.arrow.circlepath").font(.headline)
                Spacer()
                Text("最近 93 天 · 最多 100 条").font(.caption).flightSecondaryText()
            }
            Text("时间是首次观测到新地址的时刻。每项对比同一节点、同一路径的两次实测。")
                .font(.callout).flightSecondaryText()
            if let focus, !loading && !changes.contains(where: { $0.id == focus }) {
                Label("未找到通知对应的变更，记录可能已过期。可在通知记录中查看原文。", systemImage: "info.circle")
                    .font(.callout)
            }
            if changes.isEmpty && !loading {
                Text("还没有记录到出口地址变化。首次观测会建立基线。").flightSecondaryText()
            }
            ScrollView {
                LazyVStack(alignment: .leading, spacing: 10) {
                    ForEach(changes) { change in
                        entry(change)
                    }
                }
            }.id(focus)
        }
        .onAppear { selected = focus ?? changes.first?.id }
        .onChange(of: focus) { selected = $0 }
    }

    private func entry(_ change: ExitMapReport.Change) -> some View {
        let open = Binding(get: { selected == change.id }, set: { selected = $0 ? change.id : nil })
        return VStack(alignment: .leading, spacing: 9) {
            DashboardDisclosureButton(isExpanded: open) {
                VStack(alignment: .leading, spacing: 5) {
                    HStack {
                        Text(DashboardFormat.stamp.string(from: change.at)).fontWeight(.semibold)
                        Text(verbatim: change.chain ?? "节点直出").lineLimit(1).flightSecondaryText()
                        Spacer()
                        if change.members.count == 1, let first = change.members.first {
                            Text(verbatim: first.current.node).font(.callout).lineLimit(1).truncationMode(.middle)
                        } else {
                            Text("\(change.members.count) 个节点").font(.callout)
                        }
                    }
                    Text("\(change.before) → \(change.after)").font(.system(.callout, design: .monospaced))
                        .fixedSize(horizontal: false, vertical: true)
                }
            }
            if open.wrappedValue {
                ForEach(change.members.indices, id: \.self) { position in
                    let member = change.members[position]
                    Divider()
                    Text(verbatim: member.current.node).font(.headline)
                    observation("此前", member.previous)
                    observation("发现", member.current)
                }
                HStack {
                    Button("在地图中查找新 IP") { locate(change) }
                    Button("复制新 IP") {
                        NSPasteboard.general.clearContents()
                        NSPasteboard.general.setString(change.after, forType: .string)
                    }
                }.controlSize(.small)
            }
        }.dashboardCard(13)
    }

    private func observation(_ title: String, _ item: ExitObservation) -> some View {
        Text("\(title)  \(DashboardFormat.stamp.string(from: item.at))  ·  \(item.group)  ·  CF \(item.country ?? "未知")  ·  接入 \(item.colo ?? "未知")  ·  Google \(item.google?.observedCountry ?? "未确认")")
            .font(.callout).flightSecondaryText().fixedSize(horizontal: false, vertical: true).textSelection(.enabled)
    }
}
