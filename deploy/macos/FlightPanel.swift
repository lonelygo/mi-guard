import AppKit
import Foundation
import SwiftUI

struct FlightStreamDecoder {
    private var buffer = Data()
    // A detailed projection can include every connection in a 16 MiB controller snapshot.
    let maximumLineBytes: Int

    init(maximumLineBytes: Int = 32 * 1024 * 1024) { self.maximumLineBytes = maximumLineBytes }

    mutating func append(_ data: Data) throws -> [Data] {
        var lines: [Data] = []
        var start = data.startIndex
        while let newline = data[start...].firstIndex(of: 0x0A) {
            try appendChunk(data[start..<newline])
            let line = clean(buffer)
            buffer.removeAll(keepingCapacity: false)
            if !line.isEmpty { lines.append(line) }
            start = data.index(after: newline)
        }
        try appendChunk(data[start...])
        return lines
    }

    private mutating func appendChunk(_ chunk: Data) throws {
        guard chunk.count <= maximumLineBytes - buffer.count else { throw FlightStreamError.lineTooLong }
        buffer.append(chunk)
    }

    mutating func finish() throws -> [Data] {
        guard !buffer.isEmpty else { return [] }
        defer { buffer.removeAll(keepingCapacity: false) }
        guard buffer.count <= maximumLineBytes else { throw FlightStreamError.lineTooLong }
        let line = clean(buffer)
        return line.isEmpty ? [] : [line]
    }

    private func clean(_ data: Data) -> Data {
        let whitespace = CharacterSet.whitespacesAndNewlines
        guard let text = String(data: data, encoding: .utf8) else { return data }
        return Data(text.trimmingCharacters(in: whitespace).utf8)
    }
}

enum FlightStreamError: LocalizedError {
    case lineTooLong

    var errorDescription: String? { "线路快照超过大小上限，已停止读取。" }
}

enum FlightSampleState: Equatable {
    case inactive
    case connecting
    case waiting
    case interrupted
    case offline(lastOnlineAt: Date?)
    case measuring(receivedAt: Date)
    case fresh(receivedAt: Date, interval: TimeInterval)
    case stale(receivedAt: Date, age: TimeInterval)

    var allowsLiveData: Bool {
        switch self {
        case .measuring, .fresh:
            return true
        default:
            return false
        }
    }

    var hasRateSample: Bool {
        if case .fresh = self { return true }
        return false
    }
}

enum FlightCommand {
    static func arguments(configURL: URL?) -> [String] {
        var result = ["flights", "--watch", "--connections"]
        if let configURL { result += ["-c", configURL.standardizedFileURL.path] }
        return result
    }
}

protocol FlightPanelProcess: AnyObject {
    func stop()
}

protocol FlightPanelLaunching {
    func launch(reader: URL, configURL: URL?, receive: @escaping (Data) -> Void,
                failure: @escaping (Error) -> Void, finish: @escaping (Int32) -> Void) throws -> FlightPanelProcess
}

final class FlightLineChannel {
    private let lock = NSLock()
    private var decoder = FlightStreamDecoder()
    private var finished = false
    private let receive: (Data) -> Void
    private let failure: (Error) -> Void

    init(receive: @escaping (Data) -> Void, failure: @escaping (Error) -> Void) {
        self.receive = receive
        self.failure = failure
    }

    func append(_ data: Data) {
        lock.lock()
        guard !finished else { lock.unlock(); return }
        do {
            let lines = try decoder.append(data)
            lock.unlock()
            lines.forEach(receive)
        } catch {
            finished = true
            lock.unlock()
            failure(error)
        }
    }

    func finish() {
        lock.lock()
        guard !finished else { lock.unlock(); return }
        finished = true
        do {
            let lines = try decoder.finish()
            lock.unlock()
            lines.forEach(receive)
        } catch {
            lock.unlock()
            failure(error)
        }
    }
}

final class FlightSubprocessLauncher: FlightPanelLaunching {
    func launch(reader: URL, configURL: URL?, receive: @escaping (Data) -> Void,
                failure: @escaping (Error) -> Void, finish: @escaping (Int32) -> Void) throws -> FlightPanelProcess {
        let process = Process()
        let stdout = Pipe(), stderr = Pipe()
        let channel = FlightLineChannel(receive: receive, failure: failure)
        process.executableURL = reader
        process.arguments = FlightCommand.arguments(configURL: configURL)
        process.standardOutput = stdout
        process.standardError = stderr
        stdout.fileHandleForReading.readabilityHandler = { handle in
            let data = handle.availableData
            if !data.isEmpty { channel.append(data) }
        }
        stderr.fileHandleForReading.readabilityHandler = { handle in _ = handle.availableData }
        process.terminationHandler = { task in
            stdout.fileHandleForReading.readabilityHandler = nil
            stderr.fileHandleForReading.readabilityHandler = nil
            channel.append(stdout.fileHandleForReading.readDataToEndOfFile())
            channel.finish()
            finish(task.terminationStatus)
        }
        try process.run()
        return FlightSubprocess(process: process, stdout: stdout, stderr: stderr)
    }
}

final class FlightSubprocess: FlightPanelProcess {
    private let lock = NSLock()
    private var process: Process?
    private let stdout: Pipe
    private let stderr: Pipe

    init(process: Process, stdout: Pipe, stderr: Pipe) {
        self.process = process
        self.stdout = stdout
        self.stderr = stderr
    }

    func stop() {
        lock.lock()
        let running = process
        process = nil
        lock.unlock()
        stdout.fileHandleForReading.readabilityHandler = nil
        stderr.fileHandleForReading.readabilityHandler = nil
        if running?.isRunning == true { running?.terminate() }
    }

    deinit { stop() }
}

@MainActor
final class FlightPanelController: ObservableObject {
    @Published private(set) var data: FlightMapData?
    @Published private(set) var connecting = false
    @Published private(set) var streamProblem: String?

    private let reader: URL
    private let launcher: FlightPanelLaunching
    private let now: () -> Date
    private var configURL: URL?
    private var session: FlightPanelProcess?
    private var generation = 0
    private var visible = false
    private var foreground = false
    private(set) var lastSuccessfulSampleAt: Date?
    private var lastSamplingInterval: TimeInterval = 1

    init(reader: URL, configURL: URL?, launcher: FlightPanelLaunching = FlightSubprocessLauncher(),
         now: @escaping () -> Date = Date.init) {
        self.reader = reader
        self.configURL = configURL?.standardizedFileURL
        self.launcher = launcher
        self.now = now
    }

    var evidenceSource: FlightEvidenceSource {
        FlightEvidenceSource(readerURL: reader, configURL: configURL)
    }

    func sampleState(at date: Date) -> FlightSampleState {
        guard visible, foreground else { return .inactive }
        if connecting { return .connecting }
        if streamProblem != nil { return .interrupted }
        guard let data else { return .waiting }
        guard data.online else { return .offline(lastOnlineAt: lastSuccessfulSampleAt) }
        guard let receivedAt = lastSuccessfulSampleAt else { return .waiting }
        let age = max(0, date.timeIntervalSince(receivedAt))
        // The detailed foreground reader targets one frame per second. A single
        // delayed frame must not expand the stale window for another full minute.
        let staleAfter = max(5, 3 * min(lastSamplingInterval, 2))
        if age > staleAfter { return .stale(receivedAt: receivedAt, age: age) }
        guard let interval = data.activity?.intervalSeconds, interval > 0 else {
            return .measuring(receivedAt: receivedAt)
        }
        return .fresh(receivedAt: receivedAt, interval: interval)
    }

    func setVisible(_ value: Bool) {
        visible = value
        value ? startIfNeeded() : stop()
    }

    func setForeground(_ value: Bool) {
        foreground = value
        value ? startIfNeeded() : stop()
    }

    func update(configURL: URL?) {
        let next = configURL?.standardizedFileURL
        guard next != self.configURL else { return }
        stop()
        self.configURL = next
        data = nil
        clearLiveSample()
        streamProblem = nil
        startIfNeeded()
    }

    func refresh() {
        stop()
        streamProblem = nil
        startIfNeeded()
    }

    private func startIfNeeded() {
        guard visible, foreground, session == nil else { return }
        generation += 1
        let token = generation
        connecting = true
        do {
            session = try launcher.launch(reader: reader, configURL: configURL, receive: { [weak self] line in
                let frame = Result { try FlightMapData.decodeLine(line) }
                DispatchQueue.main.async { self?.receive(frame, generation: token) }
            }, failure: { [weak self] error in
                DispatchQueue.main.async { self?.fail(error, generation: token) }
            }, finish: { [weak self] status in
                DispatchQueue.main.async { self?.finish(status, generation: token) }
            })
        } catch {
            connecting = false
            streamProblem = "无法启动线路数据进程：\(error.localizedDescription)"
        }
    }

    private func receive(_ frame: Result<FlightMapData, Error>, generation token: Int) {
        guard token == generation else { return }
        do {
            let next = try frame.get()
            data = next
            if next.online {
                lastSuccessfulSampleAt = now()
                if let interval = next.activity?.intervalSeconds, interval > 0 {
                    lastSamplingInterval = interval
                }
            }
            connecting = false
            streamProblem = nil
        } catch {
            data = data?.historicalOnly()
            connecting = false
            streamProblem = "收到无法解析的线路数据：\(error.localizedDescription)"
        }
    }

    private func fail(_ error: Error, generation token: Int) {
        guard token == generation else { return }
        generation += 1
        connecting = false
        data = data?.historicalOnly()
        clearLiveSample()
        streamProblem = error.localizedDescription
        session?.stop()
        session = nil
    }

    private func finish(_ status: Int32, generation token: Int) {
        guard token == generation else { return }
        generation += 1
        data = data?.historicalOnly()
        clearLiveSample()
        session = nil
        connecting = false
        if status != 0 {
            streamProblem = "线路数据进程已退出（状态 \(status)）。"
        } else if data == nil {
            streamProblem = "线路数据进程未返回数据。"
        } else {
            streamProblem = "线路数据流已结束，可重新连接。"
        }
    }

    private func stop() {
        generation += 1
        session?.stop()
        session = nil
        connecting = false
        data = data?.historicalOnly()
        clearLiveSample()
    }

    private func clearLiveSample() {
        lastSuccessfulSampleAt = nil
        lastSamplingInterval = 1
    }
}

struct FlightLayerPicker: View {
    @Binding var exitMode: Bool

    var body: some View {
        Picker("地图内容", selection: $exitMode) {
            Text("线路流量").tag(false)
            Text("出口 IP").tag(true)
        }.labelsHidden().pickerStyle(.segmented).frame(width: 158)
    }
}

struct FlightPanel: View {
    let configURL: URL?
    private var exitMode: Binding<Bool>?
    @SwiftUI.StateObject private var controller: FlightPanelController
    @SwiftUI.State private var showingGeoInfo = false

    init(reader: URL, configURL: URL?, exitMode: Binding<Bool>? = nil) {
        self.configURL = configURL
        self.exitMode = exitMode
        _controller = SwiftUI.StateObject(wrappedValue: FlightPanelController(reader: reader, configURL: configURL))
    }

    @MainActor init(controller: FlightPanelController, configURL: URL?) {
        self.configURL = configURL
        _controller = SwiftUI.StateObject(wrappedValue: controller)
    }

    var body: some View {
        TimelineView(.periodic(from: .now, by: 1)) { timeline in
            VStack(alignment: .leading, spacing: 0) {
                header(at: timeline.date)
                VStack(alignment: .leading, spacing: 10) {
                    notices(at: timeline.date)
                    if let data = controller.data {
                        FlightMapView(data: data, sampleFresh: controller.sampleState(at: timeline.date).allowsLiveData,
                                      evidenceSource: controller.evidenceSource)
                            .frame(maxWidth: .infinity, maxHeight: .infinity)
                    } else if controller.connecting {
                        FlightPanelEmpty(symbol: "antenna.radiowaves.left.and.right", title: "正在连接 Mihomo…",
                                         detail: "首次快照到达后可查看活跃连接和守护进程观测到的历史流量。")
                    } else {
                        FlightPanelEmpty(symbol: "map", title: "尚无线路数据",
                                         detail: "检查配置后重新连接。已有历史不会因内核离线而被清除。")
                    }
                }
                .padding(.horizontal, 22).padding(.bottom, 20)
                .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
        }
        .onAppear {
            controller.setForeground(NSApplication.shared.isActive)
            controller.setVisible(true)
        }
        .onDisappear { controller.setVisible(false) }
        .onChange(of: configURL) { controller.update(configURL: $0) }
        .onReceive(NotificationCenter.default.publisher(for: NSApplication.didBecomeActiveNotification)) { _ in
            controller.setForeground(true)
        }
        .onReceive(NotificationCenter.default.publisher(for: NSApplication.didResignActiveNotification)) { _ in
            controller.setForeground(false)
        }
        .onReceive(NotificationCenter.default.publisher(for: NSApplication.didHideNotification)) { _ in
            controller.setForeground(false)
        }
        .onReceive(NotificationCenter.default.publisher(for: NSApplication.didUnhideNotification)) { _ in
            controller.setForeground(NSApplication.shared.isActive)
        }
        .onReceive(NotificationCenter.default.publisher(for: NSWindow.didMiniaturizeNotification)) { _ in
            controller.setForeground(false)
        }
        .onReceive(NotificationCenter.default.publisher(for: NSWindow.didDeminiaturizeNotification)) { _ in
            controller.setForeground(NSApplication.shared.isActive)
        }
    }

    private func header(at date: Date) -> some View {
        let sample = controller.sampleState(at: date)
        return HStack(spacing: 12) {
            Text("飞行地图").font(.system(size: 26, weight: .semibold)).accessibilityAddTraits(.isHeader)
            if let exitMode { FlightLayerPicker(exitMode: exitMode) }
            Spacer()
            if controller.connecting { ProgressView().controlSize(.small).accessibilityLabel("正在连接线路数据") }
            if let notice = controller.data?.geoNotice {
                Button { showingGeoInfo.toggle() } label: {
                    Image(systemName: "info.circle").frame(width: 20, height: 20)
                }
                .buttonStyle(.plain)
                .help("地区信息")
                .accessibilityLabel("地区信息")
                .accessibilityValue(notice)
                .popover(isPresented: $showingGeoInfo, arrowEdge: .top) {
                    VStack(alignment: .leading, spacing: 7) {
                        Label("地区信息", systemImage: "location.circle").font(.headline)
                        Text(verbatim: notice).font(.callout).foregroundColor(.secondary)
                            .fixedSize(horizontal: false, vertical: true).textSelection(.enabled)
                    }
                    .padding(14).frame(width: 330, alignment: .leading)
                }
            }
            FlightOnlineBadge(state: sample, generatedAt: controller.data?.generatedAt)
            Button(action: controller.refresh) { Label("重新连接", systemImage: "arrow.clockwise") }
                .disabled(controller.connecting)
        }
        .padding(.horizontal, 22).padding(.top, 18).padding(.bottom, 15)
    }

    @ViewBuilder private func notices(at date: Date) -> some View {
        if case let .stale(_, age) = controller.sampleState(at: date) {
            FlightNotice(symbol: "clock.badge.exclamationmark", title: "实时数据已停滞",
                         detail: "已 \(FlightPanelFormat.elapsed(age)) 没有收到新的在线样本。当前显示的是最后一次快照，等待恢复或重新连接。",
                         color: .orange, retry: controller.refresh)
        }
        if let problem = controller.streamProblem {
            FlightNotice(symbol: "exclamationmark.arrow.triangle.2.circlepath", title: "数据连接中断", detail: problem,
                         color: .orange, retry: controller.refresh)
        }
        if let error = controller.data?.liveError {
            FlightNotice(symbol: "bolt.slash", title: "实时线路暂不可用", detail: error, color: .orange)
        } else if controller.data?.online == false && !controller.connecting && controller.streamProblem == nil {
            FlightNotice(symbol: "bolt.slash", title: "Mihomo 当前离线",
                         detail: "历史地图仍可查看。重新上线后点击重新连接即可恢复实时线路。", color: .orange)
        }
        if let error = controller.data?.historyError {
            FlightNotice(symbol: "clock.badge.exclamationmark", title: "部分历史暂不可用", detail: error, color: .orange)
        }
    }
}

private struct FlightOnlineBadge: View {
    let state: FlightSampleState
    let generatedAt: Date?

    private var presentation: (String, Color) {
        switch state {
        case .fresh, .measuring: return ("内核在线", .green)
        case .stale: return ("数据停滞", .orange)
        case .offline: return ("内核离线", .orange)
        case .interrupted: return ("线路中断", .orange)
        case .inactive, .connecting, .waiting: return ("等待状态", .secondary)
        }
    }

    private var detail: String {
        switch state {
        case let .stale(receivedAt, age):
            return "最后收到在线样本：\(FlightPanelFormat.stamp.string(from: receivedAt))，已停滞 \(FlightPanelFormat.elapsed(age))。"
        case let .offline(lastOnlineAt):
            if let lastOnlineAt {
                return "Mihomo 当前离线。最后在线样本：\(FlightPanelFormat.stamp.string(from: lastOnlineAt))。"
            }
            return "Mihomo 当前离线，尚未收到在线样本。"
        case .measuring:
            return timestampDetail(suffix: "在线连接已收到，速率仍在等待下一帧计算。")
        case .fresh:
            return timestampDetail(suffix: "实时速率来自最近两个在线样本。")
        case .interrupted:
            return "线路数据进程已中断。"
        case .connecting:
            return "正在连接线路数据进程。"
        case .waiting:
            return "等待 Mihomo 返回第一帧状态。"
        case .inactive:
            return "地图当前不在前台，实时采样已暂停。"
        }
    }

    private func timestampDetail(suffix: String) -> String {
        guard let generatedAt else { return suffix }
        return "内核样本更新于 \(FlightPanelFormat.stamp.string(from: generatedAt))。\(suffix)"
    }

    var body: some View {
        HStack(spacing: 6) {
            Circle().fill(presentation.1)
                .frame(width: 7, height: 7)
            Text(presentation.0).font(.caption.weight(.medium))
        }
        .padding(.horizontal, 9).padding(.vertical, 5)
        .background(Capsule().fill(Color.secondary.opacity(0.12)))
        .help(detail)
        .accessibilityLabel(presentation.0)
        .accessibilityValue(detail)
    }
}

private struct FlightNotice: View {
    let symbol: String
    let title: String
    let detail: String
    let color: Color
    var retry: (() -> Void)? = nil

    var body: some View {
        HStack(alignment: .top, spacing: 10) {
            Image(systemName: symbol).foregroundColor(color).frame(width: 20).accessibilityHidden(true)
            VStack(alignment: .leading, spacing: 3) {
                Text(title).font(.callout.weight(.semibold))
                Text(verbatim: detail).font(.caption).foregroundColor(.secondary).textSelection(.enabled)
            }
            Spacer(minLength: 8)
            if let retry { Button("重试", action: retry).controlSize(.small) }
        }
        .padding(11).frame(maxWidth: .infinity, alignment: .leading)
        .background(RoundedRectangle(cornerRadius: 10).fill(color.opacity(0.075)))
        .overlay(RoundedRectangle(cornerRadius: 10).strokeBorder(color.opacity(0.20), lineWidth: 0.7))
    }
}

private struct FlightPanelEmpty: View {
    let symbol: String
    let title: String
    let detail: String

    var body: some View {
        VStack(spacing: 8) {
            Image(systemName: symbol).font(.title2).foregroundColor(.secondary).accessibilityHidden(true)
            Text(title).font(.headline)
            Text(detail).font(.callout).foregroundColor(.secondary).multilineTextAlignment(.center)
        }
        .frame(maxWidth: .infinity).padding(.vertical, 48)
        .background(RoundedRectangle(cornerRadius: 12).fill(Color(nsColor: .controlBackgroundColor)))
    }
}

private enum FlightPanelFormat {
    static func elapsed(_ seconds: TimeInterval) -> String {
        let value = max(0, Int(seconds.rounded(.down)))
        if value < 60 { return "\(value) 秒" }
        return "\(value / 60) 分 \(value % 60) 秒"
    }

    static let stamp: DateFormatter = {
        let value = DateFormatter()
        value.locale = Locale(identifier: "zh_CN")
        value.timeZone = .autoupdatingCurrent
        value.dateFormat = "M月d日 HH:mm:ss"
        return value
    }()
}
