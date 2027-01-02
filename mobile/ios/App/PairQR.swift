import SwiftUI
import AVFoundation
import VisionKit
import CoreImage.CIFilterBuiltins

// Optical input is scoped to the current six-digit challenge. No addresses,
// links or account data are accepted from the camera.
enum PairQR {
    static let prefix = "kitehop:pair:1:"

    static func digits(_ value: String) -> String? {
        guard value.hasPrefix(prefix) else { return nil }
        let suffix = value.dropFirst(prefix.count)
        guard suffix.utf8.count == 6, suffix.utf8.allSatisfy({ (48...57).contains($0) }) else { return nil }
        return String(suffix)
    }

    static func image(_ code: String) -> CGImage? {
        let value = prefix + code
        guard digits(value) != nil else { return nil }
        let filter = CIFilter.qrCodeGenerator()
        filter.message = Data(value.utf8)
        filter.correctionLevel = "M"
        guard let output = filter.outputImage else { return nil }
        return CIContext().createCGImage(output, from: output.extent)
    }
}

struct PairingCodeImage: View {
    let digits: String
    @State private var rendered: (String, CGImage)?
    var body: some View {
        ZStack {
            if let rendered, rendered.0 == digits {
                Image(decorative: rendered.1, scale: 1).interpolation(.none).resizable()
                    .frame(width: 162, height: 162).padding(22)
                    .background(.white, in: RoundedRectangle(cornerRadius: 20))
                    .accessibilityHidden(true)
            }
        }.frame(width: 206, height: 206).task(id: digits) {
            let image = await Task.detached { PairQR.image(digits) }.value
            if !Task.isCancelled, let image { rendered = (digits, image) }
        }
    }
}

struct ScanPairingCode: View {
    @Environment(\.scenePhase) private var phase
    @Environment(\.isEnabled) private var enabled
    @State private var requested = false
    @State private var scanning = false
    @State private var unavailable = false
    @State private var invalid = false
    let accept: (String) -> Void

    private func stop() {
        requested = false
        scanning = false
        invalid = false
    }

    var body: some View {
        VStack(spacing: 10) {
            if requested {
                if scanning && phase == .active && enabled {
                    Scanner { raw in
                        guard requested, scanning, enabled, phase == .active else { return }
                        guard let digits = PairQR.digits(raw) else { invalid = true; return }
                        stop()
                        accept(digits)
                    } failed: {
                        guard requested, scanning, enabled, phase == .active else { return }
                        stop()
                        unavailable = true
                    }
                    .frame(maxWidth: 400).frame(height: 218)
                    .clipShape(RoundedRectangle(cornerRadius: 20))
                }
                Button("Stop scanning", action: stop).buttonStyle(SecondaryButtonStyle())
                if invalid { Text("Scan the code shown in KiteHop.").foregroundStyle(Color.muted) }
            } else {
                Button {
                    unavailable = false
                    requested = true
                } label: {
                    Label("Scan pairing code", systemImage: "qrcode.viewfinder")
                }.buttonStyle(PrimaryButtonStyle())
                if unavailable { Text("Camera unavailable. Enter the six digits instead.").foregroundStyle(Color.muted) }
            }
        }
        .task(id: requested) {
            guard requested else { return }
            let permitted = DataScannerViewController.isSupported ? await AVCaptureDevice.requestAccess(for: .video) : false
            guard !Task.isCancelled, requested else { return }
            guard permitted, DataScannerViewController.isAvailable else {
                stop()
                unavailable = true
                return
            }
            scanning = true
        }
        .onChange(of: phase) { _, next in
            if next == .background || (next == .inactive && scanning) { stop() }
        }
        .onChange(of: enabled) { _, value in if !value { stop() } }
        .onDisappear(perform: stop)
    }
}

private struct Scanner: UIViewControllerRepresentable {
    let found: (String) -> Void
    let failed: () -> Void

    func makeCoordinator() -> Coordinator { Coordinator() }
    func makeUIViewController(context: Context) -> DataScannerViewController {
        let view = DataScannerViewController(recognizedDataTypes: [.barcode(symbologies: [.qr])],
                                             recognizesMultipleItems: false, isHighlightingEnabled: true)
        view.delegate = context.coordinator
        context.coordinator.parent = self
        return view
    }
    func updateUIViewController(_ view: DataScannerViewController, context: Context) {
        context.coordinator.parent = self
        guard !view.isScanning else { return }
        do { try view.startScanning() }
        catch { Task { @MainActor in context.coordinator.parent?.failed() } }
    }
    static func dismantleUIViewController(_ view: DataScannerViewController, coordinator: Coordinator) {
        coordinator.parent = nil
        view.stopScanning()
    }
    @MainActor final class Coordinator: NSObject, DataScannerViewControllerDelegate {
        var parent: Scanner?
        func dataScanner(_ scanner: DataScannerViewController, didAdd added: [RecognizedItem],
                         allItems: [RecognizedItem]) {
            for case .barcode(let barcode) in added {
                if let text = barcode.payloadStringValue { parent?.found(text); return }
            }
        }
        func dataScanner(_ scanner: DataScannerViewController, becameUnavailableWithError error: DataScannerViewController.ScanningUnavailable) {
            parent?.failed()
        }
    }
}
