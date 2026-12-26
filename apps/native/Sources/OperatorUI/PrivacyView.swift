#if canImport(SwiftUI)
import SwiftUI

/// Explains what is stored in the Keychain, what stays in memory, what leaves the device,
/// and how to revoke a lost device. Reached from Settings -> About.
struct PrivacyView: View {
    var body: some View {
        Form {
            ForEach(PrivacyInfo.sections) { section in
                Section {
                    ForEach(section.items) { item in
                        VStack(alignment: .leading, spacing: 4) {
                            Text(item.title)
                                .font(.headline)
                            Text(item.detail)
                                .font(.subheadline)
                                .foregroundStyle(.secondary)
                                .fixedSize(horizontal: false, vertical: true)
                        }
                        .padding(.vertical, 2)
                    }
                } header: {
                    Text(section.title)
                } footer: {
                    if let footer = section.footer {
                        Text(footer)
                            .lineLimit(nil)
                            .fixedSize(horizontal: false, vertical: true)
                    }
                }
            }
        }
        .formStyle(.grouped)
        .navigationTitle("Privacy & Data")
        #if os(iOS)
        .navigationBarTitleDisplayMode(.inline)
        #else
        .frame(minWidth: 480, idealWidth: 540, minHeight: 480, idealHeight: 560)
        #endif
    }
}
#endif
