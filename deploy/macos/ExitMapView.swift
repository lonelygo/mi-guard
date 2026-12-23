import SwiftUI

struct ExitMapView: View {
    let source: ExitProbeSource
    @Binding var exitMode: Bool
    @Binding var requestedID: String?
    @ObservedObject var controller: ExitMapController
    @SwiftUI.State private var filter = ExitMapFilter()
    @SwiftUI.State private var showHistory = false
    @SwiftUI.State private var focus: String?
    @SwiftUI.State private var confirming = false

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            header
            if let message = controller.problem ?? controller.notice {
                Text(verbatim: message).font(.callout).fixedSize(horizontal: false, vertical: true).textSelection(.enabled)
            }
            if let report = controller.data {
                if showHistory {
                    ExitEventView(changes: report.changes, focus: focus, loading: controller.busy) { event in
                        filter.locate(event)
                        focus = nil
                        showHistory = false
                    }
                } else {
                    ExitMapContent(report: report, filter: $filter, busy: controller.busy,
                                   surveying: controller.surveying, confirm: { confirming = true }, stop: {
                        controller.stop()
                        controller.refresh(source, notice: "已停止补测，保留已完成的记录。")
                    })
                    .alert("通过隔离入口补测本组？", isPresented: $confirming,
                           presenting: report.groups?.first(where: { $0.name == filter.group })) { group in
                        Button("取消", role: .cancel) {}
                        Button("开始补测") { controller.survey(group, source: source) }
                    } message: { group in
                        let cap = DashboardFormat.bytes(report.probeBytes * Int64(group.surveyCount))
                        let policy = report.allowOverBudget ? "已允许超额，仍会计入账本。" : "剩余额度不足时停止。"
                        Text("\(group.name) · \(group.surveyCount) 个节点\n查询 Cloudflare 出口和 Google 地区，不测带宽、不切换业务组。Google 响应体逐个预留，合计最多 \(cap)。\(policy)")
                    }
                }
            } else {
                Spacer()
                if controller.busy { ProgressView("正在读取出口记录…").frame(maxWidth: .infinity) }
                Spacer()
            }
        }
        .padding(.horizontal, 22).padding(.top, 18).padding(.bottom, 18)
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
        .onAppear { open(requestedID) }
        .onChange(of: requestedID) { id in if let id { open(id) } }
        .onDisappear { controller.close(source) }
    }

    private func open(_ id: String?) {
        if let id {
            focus = id
            requestedID = nil
            showHistory = true
        }
        controller.refresh(source, event: focus)
    }

    private var header: some View {
        HStack(spacing: 12) {
            Text("飞行地图").font(.system(size: 26, weight: .semibold)).accessibilityAddTraits(.isHeader)
            FlightLayerPicker(exitMode: $exitMode)
            Spacer()
            if controller.busy { ProgressView().controlSize(.small).accessibilityLabel("正在读取出口") }
            if let report = controller.data {
                Button {
                    focus = nil
                    showHistory.toggle()
                } label: {
                    if showHistory { Label("返回地图", systemImage: "map") }
                    else { Label("变更记录 \(report.changes.count)", systemImage: "clock.arrow.circlepath") }
                }
                .disabled(controller.surveying)
            }
            Button { controller.refresh(source, event: focus) } label: {
                Label("刷新", systemImage: "arrow.clockwise")
            }.disabled(controller.busy).help("重新读取内核清单和本地记录，不发起测速")
        }
    }
}

struct ExitMapContent: View {
    let report: ExitMapReport
    @Binding var filter: ExitMapFilter
    let busy, surveying: Bool
    let confirm, stop: () -> Void
    @SwiftUI.State private var explain = false
    @Environment(\.flightUsesDracula) private var dracula

    var body: some View {
        let index = ExitMapIndex(report: report, filter: filter)
        VStack(alignment: .leading, spacing: 9) {
            toolbar
            if let warnings = report.warnings, !warnings.isEmpty {
                Text(warnings.joined(separator: " ")).font(.callout).fixedSize(horizontal: false, vertical: true)
            }
            summary(index)
            GeometryReader { proxy in
                let detailHeight = min(366, max(246, proxy.size.height * 0.46))
                VStack(alignment: .leading, spacing: 11) {
                    ExitRegionMap(index: index, filter: $filter)
                        .frame(maxWidth: .infinity, maxHeight: .infinity)
                    ExitAddressBrowser(index: index, filter: $filter, generatedAt: report.generatedAt)
                        .frame(height: min(detailHeight, proxy.size.height * 0.65))
                }
            }
        }
        .onChange(of: filter.group) { _ in clearRegion() }
        .onChange(of: filter.search) { value in
            if value != filter.exactIP { filter.exactIP = nil }
            clearRegion()
        }
        .onChange(of: filter.mismatchesOnly) { _ in clearRegion() }
    }

    private func clearRegion() {
        filter.country = nil
        filter.selectedIP = nil
    }

    private var groups: [ExitMapReport.Group] { report.groups ?? [] }
    private var selected: ExitMapReport.Group? { groups.first { $0.name == filter.group } }

    private var toolbar: some View {
        HStack(spacing: 9) {
            Picker("出口类型", selection: Binding(get: { filter.final }, set: { filter = ExitMapFilter(final: $0) })) {
                Text("节点直出").tag(false)
                Text("链式最终").tag(true)
            }.labelsHidden().pickerStyle(.segmented).frame(width: 147)
                .disabled(surveying)
            if !filter.final {
                Picker("策略组", selection: $filter.group) {
                    Text("全部节点").tag("")
                    ForEach(groups) { group in
                        Text(verbatim: group.name + (group.chain == nil ? "" : " · 前置")).tag(group.name)
                    }
                }
                .labelsHidden().frame(minWidth: 112, idealWidth: 163, maxWidth: 215)
                .disabled(surveying || groups.isEmpty)
                .onChange(of: groups.map(\.name)) { names in
                    if !names.contains(filter.group) { filter.group = "" }
                }
                if surveying {
                    Button("停止补测", action: stop)
                } else {
                    Button("补测本组…", action: confirm)
                        .disabled(busy || !(selected.map(report.canSurvey) ?? false))
                        .help(surveyHint)
                }
            }
            HStack(spacing: 4) {
                Image(systemName: "magnifyingglass").flightSecondaryText()
                TextField("接入 / 出口 IP、节点或城市", text: $filter.search).textFieldStyle(.plain)
                if !filter.search.isEmpty {
                    Button { filter.search = "" } label: { Image(systemName: "xmark.circle.fill") }
                        .buttonStyle(.plain).accessibilityLabel("清除搜索")
                }
            }
            .padding(.horizontal, 7).frame(minWidth: 104, maxWidth: .infinity, minHeight: 23)
            .background(Color.primary.opacity(0.055), in: RoundedRectangle(cornerRadius: 6))
            .overlay(RoundedRectangle(cornerRadius: 6).strokeBorder(Color.secondary.opacity(0.3), lineWidth: 0.6))
            Toggle("仅看差异", isOn: $filter.mismatchesOnly).toggleStyle(.button).fixedSize()
                .help("只看最近一次同轮查询中，Cloudflare 与 Google 地区不同的出口")
        }
    }

    private var surveyHint: String {
        guard let group = selected else { return "先选择一个直出组" }
        guard group.surveyCount > 0 else { return "此组没有可用的隔离直出路径，请选普通节点组" }
        if !report.canSurvey(group) { return "请检查测速账本和剩余额度" }
        return "仅检查可隔离的 \(group.surveyCount) 个节点的 IP 和地区，不切换业务组"
    }

    private func summary(_ index: ExitMapIndex) -> some View {
        HStack(spacing: 9) {
            if filter.country == "US" && index.usDetail && index.visible.count < index.addresses.count {
                Button {
                    filter.country = nil
                } label: {
                    Label("全部地区", systemImage: "chevron.left")
                }.buttonStyle(.plain).foregroundColor(DashboardStyle.accent).fixedSize()
            }
            Text("\(index.independent) 个独立 IP").fontWeight(.semibold)
            Text("已观测 \(index.observed)/\(index.total)").flightSecondaryText()
            if index.differences > 0 {
                Label("\(index.differences) 个差异", systemImage: "exclamationmark.triangle")
                    .foregroundColor(dracula ? FlightAppearancePalette.orange : .primary)
            }
            Spacer(minLength: 4)
            if index.hasCities && index.missingCities > 0 {
                Text("美国 \(index.missingCities) 个 IP 仅到国家").flightSecondaryText()
            } else if index.usDetail {
                Text("美国 · DB-IP 城市估算").flightSecondaryText()
            } else {
                Text(index.hasCities ? "美国按城市估算 · 数字为 IP 数" : "CF 地区 · IP 数").flightSecondaryText()
            }
            Button { explain.toggle() } label: { Image(systemName: "info.circle") }
                .buttonStyle(.plain).accessibilityLabel("定位与测速说明")
                .popover(isPresented: $explain) {
                    VStack(alignment: .leading, spacing: 8) {
                        Text("如何读这张图").font(.headline)
                        Text("美国出口按实测 IP 在本机估算城市。点城市放大美国地图，点另一座城市查看对应 IP。没有城市数据时只显示美国。其他地区按 Cloudflare 返回的国家或地区汇总。")
                        Text("城市标记表示大致范围，无法确认具体机房。CF 接入点只表示处理请求的 Cloudflare 机房。")
                        Text("每个节点取最近一次实测 IP，按地址去重。已选表示内核组的当前选择。超过 24 小时的观测会标为旧记录。")
                        Text("测速接入取自下载连接，探测接入取自出口探测，地区按本机 IP 库估算。× 表示流数。HTTP 204 延迟单独测量。Google 地区来自同一线路的匿名条款页。")
                        Text("同一出口可能有不同接入。IP 和地区不能确认实际中转路径，测速时的出口也可能与最近观测不同。")
                        Text("城市估算源自 [DB-IP](https://db-ip.com/db/download/ip-to-city-lite) 2026 年 12 月离线库（[CC BY 4.0](https://creativecommons.org/licenses/by/4.0/)），仅保留美国范围并对坐标取整到 0.1°。州界来自 Natural Earth。")
                        Text("清单更新于 " + DashboardFormat.stamp.string(from: report.generatedAt)).flightSecondaryText()
                    }.font(.callout).fixedSize(horizontal: false, vertical: true)
                        .padding(15).frame(width: 335, alignment: .leading)
                }
            Text(DashboardFormat.seconds.string(from: report.generatedAt)).flightSecondaryText()
                .help("清单刷新时间，节点实际观测时间见下方")
        }.font(.callout).monospacedDigit().lineLimit(1)
    }
}
