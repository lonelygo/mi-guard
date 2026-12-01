import AppKit
import SwiftUI

/// Clipboard-only editor. Its parent creates it only for a pinned connection,
/// so incidental pointer hover never exposes a copy action.
struct FlightRuleEditor: View {
    let host: String
    let policies: [String]

    @State private var selectedPolicy: String?
    @State private var mode = FlightRuleMode.exact
    @State private var copied = false

    private var builder: FlightRuleBuilder? {
        try? FlightRuleBuilder(host: host, policies: policies,
                               publicSuffixList: FlightRuleResources.publicSuffixList)
    }

    private var preview: Result<String, FlightRuleError> {
        guard let builder else { return .failure(.invalidHost) }
        do { return .success(try builder.preview(policy: selectedPolicy, mode: mode)) }
        catch let error as FlightRuleError { return .failure(error) }
        catch { return .failure(.invalidHost) }
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            Divider()
            Text("复制分流规则").font(.caption.weight(.semibold))
            Picker("策略组", selection: $selectedPolicy) {
                Text("请选择策略组").tag(nil as String?)
                ForEach(Array(policies.enumerated()), id: \.offset) { _, policy in
                    Text(verbatim: policy).tag(Optional(policy))
                }
            }
            .labelsHidden().pickerStyle(.menu).controlSize(.small)

            if builder?.registrableDomain != nil {
                Picker("匹配范围", selection: $mode) {
                    ForEach(FlightRuleMode.allCases) { item in Text(item.title).tag(item) }
                }
                .labelsHidden().pickerStyle(.segmented).controlSize(.small)
            }

            switch preview {
            case .success(let text):
                HStack(alignment: .top, spacing: 7) {
                    Text(verbatim: text).font(.caption.monospaced()).textSelection(.enabled)
                        .lineLimit(3).frame(maxWidth: .infinity, alignment: .leading)
                    Button {
                        NSPasteboard.general.clearContents()
                        NSPasteboard.general.setString(text, forType: .string)
                        copied = true
                    } label: {
                        Image(systemName: copied ? "checkmark" : "doc.on.doc")
                    }
                    .buttonStyle(.borderless).help("复制 YAML 规则到剪贴板")
                }
                .padding(7).background(Color.primary.opacity(0.055), in: RoundedRectangle(cornerRadius: 6))
            case .failure(let error):
                Text(error.localizedDescription).font(.caption).foregroundColor(.secondary)
            }
        }
        .onChange(of: selectedPolicy) { _ in copied = false }
        .onChange(of: mode) { _ in copied = false }
        .onChange(of: host) { _ in mode = .exact; selectedPolicy = nil; copied = false }
        .accessibilityElement(children: .contain)
    }
}
