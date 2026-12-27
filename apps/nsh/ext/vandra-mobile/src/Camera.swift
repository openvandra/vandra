import AVFoundation
import CoreImage
import Foundation

private let cameraQueue = DispatchQueue(label: "org.openvandra.preview.camera")
private let cameraLock = NSLock()
private var cameraID: UInt32 = 0
private var cameraSession: AVCaptureSession?
private var cameraFrame: Data?
private var cameraDelegate: CameraFrames?
private final class CameraFrames: NSObject, AVCaptureVideoDataOutputSampleBufferDelegate {
    let id: UInt32
    let context = CIContext()
    var last = CFAbsoluteTimeGetCurrent()
    init(_ id: UInt32) { self.id = id }
    func captureOutput(_ output: AVCaptureOutput, didOutput buffer: CMSampleBuffer, from connection: AVCaptureConnection) {
        let now = CFAbsoluteTimeGetCurrent()
        guard now - last >= 0.1, let pixels = CMSampleBufferGetImageBuffer(buffer) else { return }
        last = now
        let image = CIImage(cvPixelBuffer: pixels)
        let scale = min(1, 640 / max(image.extent.width, image.extent.height))
        let resized = image.transformed(by: CGAffineTransform(scaleX: scale, y: scale))
        guard let data = context.jpegRepresentation(of: resized, colorSpace: CGColorSpaceCreateDeviceRGB(), options: [kCGImageDestinationLossyCompressionQuality as CIImageRepresentationOption: 0.6]), data.count <= 192 * 1024 else { return }
        cameraLock.lock()
        if cameraID == id { cameraFrame = data }
        cameraLock.unlock()
    }
}
@_cdecl("vandra_camera_start")
func cameraStart(_ id: UInt32) -> Int32 {
    cameraLock.lock()
    guard cameraID == 0 else { cameraLock.unlock(); return 4 }
    cameraID = id
    cameraFrame = nil
    cameraLock.unlock()
    let done = DispatchSemaphore(value: 0)
    var result: Int32 = 3
    AVCaptureDevice.requestAccess(for: .video) { allowed in
        cameraQueue.async {
            cameraLock.lock()
            let current = cameraID == id
            cameraLock.unlock()
            guard current else { done.signal(); return }
            guard allowed else { result = 1; done.signal(); return }
            guard let device = AVCaptureDevice.default(for: .video), let input = try? AVCaptureDeviceInput(device: device) else { result = 2; done.signal(); return }
            let session = AVCaptureSession()
            session.sessionPreset = .vga640x480
            let output = AVCaptureVideoDataOutput()
            output.alwaysDiscardsLateVideoFrames = true
            let delegate = CameraFrames(id)
            output.setSampleBufferDelegate(delegate, queue: cameraQueue)
            guard session.canAddInput(input), session.canAddOutput(output) else { result = 2; done.signal(); return }
            session.addInput(input)
            session.addOutput(output)
            cameraSession = session
            cameraDelegate = delegate
            session.startRunning()
            result = 0
            done.signal()
            cameraQueue.asyncAfter(deadline: .now() + 120) { cameraStop(id) }
        }
    }
    if done.wait(timeout: .now() + 30) == .timedOut { cameraStop(id); return 3 }
    if result != 0 { cameraStop(id) }
    return result
}
@_cdecl("vandra_camera_next")
func cameraNext(_ id: UInt32, _ reply: @convention(c) (UnsafePointer<CChar>?, Int32) -> Void) {
    cameraLock.lock()
    guard cameraID == id else { cameraLock.unlock(); reply(nil, 4); return }
    let frame = cameraFrame
    cameraFrame = nil
    cameraLock.unlock()
    if let frame { frame.base64EncodedString().withCString { reply($0, 0) } }
    else { reply(nil, 0) }
}
@_cdecl("vandra_camera_stop")
func cameraStop(_ id: UInt32) {
    cameraLock.lock()
    guard cameraID == id else { cameraLock.unlock(); return }
    cameraID = 0
    cameraFrame = nil
    cameraLock.unlock()
    cameraQueue.async {
        cameraSession?.stopRunning()
        cameraSession = nil
        cameraDelegate = nil
    }
}
