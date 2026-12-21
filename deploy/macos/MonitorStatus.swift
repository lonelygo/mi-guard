import SwiftUI

struct MonitorStatusView: View {
    let monitor: DashboardMonitor
    @SwiftUI.State private var expanded = false
    @Environment(\.flightUsesDracula) private var dracula

    private var warning: Color { dracula ? FlightAppearancePalette.orange : Color(nsColor: .systemOrange) }
    private var attention: Bool {
        monitor.running != true || monitor.readError == true || monitor.jobs.contains(where: \.needsAttention)
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 11) {
            DashboardDisclosureButton(isExpanded: $expanded) {
                Label("监测状态", systemImage: "waveform.path.ecg").font(.headline)
                Spacer(minLength: 8)
                if attention { Image(systemName: "exclamationmark.triangle").foregroundColor(warning) }
                Text(monitor.summary).font(.callout.weight(.medium)).monospacedDigit()
                    .multilineTextAlignment(.trailing)
            }
            if expanded {
                if monitor.running == false {
                    Text("此账本没有正在运行的守护进程。请检查服务和配置文件是否对应。")
                        .font(.callout).fixedSize(horizontal: false, vertical: true)
                } else if monitor.readError == true {
                    Text("调度记录读取失败，请检查配置与账本的读取权限。").font(.callout)
                }
                ForEach(groups, id: \.self) { group in
                    Divider()
                    HStack {
                        Text(verbatim: group).font(.headline).lineLimit(1)
                        Spacer()
                        Text("最近执行").frame(width: 91, alignment: .trailing)
                        Text("最近有效").frame(width: 91, alignment: .trailing)
                        Text("预计下次").frame(width: 91, alignment: .trailing)
                    }.font(.caption).flightSecondaryText()
                    ForEach(monitor.jobs.filter { $0.group == group }) { job in
                        row(job)
                    }
                }
                Text("最近有效指已取得明确结果，含地区不符。完整扫描按启动时间估算下次执行，调度可能因休眠或任务占用延后。")
                    .fixedSize(horizontal: false, vertical: true).font(.caption).flightSecondaryText()
            }
        }.dashboardCard(13)
    }

    private var groups: [String] {
        var seen: Set<String> = []
        return monitor.jobs.map(\.group).filter { seen.insert($0).inserted }
    }

    private func row(_ job: DashboardMonitor.Job) -> some View {
        VStack(alignment: .leading, spacing: 4) {
            HStack {
                Text(job.title).frame(width: 92, alignment: .leading).help(job.chain ?? job.title)
                if job.needsAttention { Image(systemName: "exclamationmark.circle").foregroundColor(warning) }
                Text(job.result).fontWeight(.medium)
                Spacer(minLength: 2)
                timestamp(job.at)
                timestamp(job.lastValid)
                timestamp(job.next, late: job.overdue == true)
            }.font(.callout)
            if let gap = job.shortfall, gap > 0 {
                Text("按单次预留，尚缺 \(gap.formatted()) B。\(job.kind == "sweep" ? "完整扫描按单节点计算。" : "")")
                    .font(.caption).flightSecondaryText().padding(.leading, 100)
            }
        }
    }

    private func timestamp(_ date: Date?, late: Bool = false) -> some View {
        let label = date.map { (Calendar.current.isDateInToday($0) ? DashboardFormat.seconds : DashboardFormat.shortStamp).string(from: $0) }
        return Text(label ?? "—").monospacedDigit().fontWeight(late ? .semibold : .regular)
            .foregroundColor(late ? warning : .primary)
            .frame(width: 91, alignment: .trailing)
            .help(date.map { (late ? "已逾期 " : "") + DashboardFormat.stamp.string(from: $0) } ?? "暂无记录")
    }
}
