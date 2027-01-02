import XCTest
import CoreImage
import SwiftUI
@testable import KiteHopSample

final class PairQRTests: XCTestCase {
    func testPairingCodeRoundTrip() throws {
        let cg = try XCTUnwrap(PairQR.image("000456"))
        let image = CIImage(cgImage: cg).transformed(by: .init(scaleX: 12, y: 12))
        let white = CIImage(color: CIColor.white).cropped(to: image.extent.insetBy(dx: -60, dy: -60))
        let reader = try XCTUnwrap(CIDetector(ofType: CIDetectorTypeQRCode, context: nil))
        let qr = try XCTUnwrap(reader.features(in: image.composited(over: white)).first as? CIQRCodeFeature)
        XCTAssertEqual(qr.messageString, "kitehop:pair:1:000456")
        XCTAssertEqual(PairQR.digits(qr.messageString ?? ""), "000456")
        for text in ["000456", "kitehop:pair:1:12345", "kitehop:pair:1:１２３４５６",
                     "kitehop:pair:1:000456\n", "kitehop:pair:2:000456", "https://example.org"] {
            XCTAssertNil(PairQR.digits(text))
        }
    }

    @MainActor
    func testRenderedCodeChangesWithChallenge() async throws {
        let controller = UIHostingController(rootView: PairingCodeImage(digits: "000456"))
        let window = UIWindow(windowScene: try XCTUnwrap(UIApplication.shared.connectedScenes.first as? UIWindowScene))
        window.rootViewController = controller
        window.isHidden = false
        defer { window.isHidden = true }
        let reader = try XCTUnwrap(CIDetector(ofType: CIDetectorTypeQRCode, context: nil))
        for value in ["000456", "654321"] {
            controller.rootView = PairingCodeImage(digits: value)
            var result: String?
            for _ in 0..<25 {
                try await Task.sleep(for: .milliseconds(80))
                let bounds = controller.view.bounds
                let frame = CGRect(x: bounds.midX - 140, y: bounds.midY - 156, width: 280, height: 312)
                let shot = UIGraphicsImageRenderer(bounds: frame).image { _ in
                    controller.view.drawHierarchy(in: bounds, afterScreenUpdates: true)
                }
                if let image = shot.cgImage {
                    let codes = reader.features(in: CIImage(cgImage: image))
                    result = (codes.first as? CIQRCodeFeature)?.messageString
                    if result == PairQR.prefix + value { break }
                }
            }
            XCTAssertEqual(result, PairQR.prefix + value)
        }
    }

    func testPicturesHaveOneHeightAndBoundedWidth() {
        XCTAssertEqual(TileShape.width(nil), 92)
        XCTAssertEqual(TileShape.width(CGSize(width: 9, height: 100)), 69)
        XCTAssertEqual(TileShape.width(CGSize(width: 130, height: 100)), 119.6, accuracy: 0.01)
        XCTAssertEqual(TileShape.width(CGSize(width: 900, height: 100)), 92 * 16 / 9, accuracy: 0.01)
    }
}
