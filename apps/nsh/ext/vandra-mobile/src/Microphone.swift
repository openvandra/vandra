import AVFoundation
import Foundation

private let audioLock = NSLock()
private var audioID: UInt32 = 0
struct PcmFrames {
    private var frames: [Data] = []
    mutating func append(_ data: Data) -> Bool {
        guard !data.isEmpty, data.count <= 8192, data.count % 2 == 0, frames.count < 32 else { return false }
        frames.append(data)
        return true
    }
    mutating func take() -> Data? { frames.isEmpty ? nil : frames.removeFirst() }
    mutating func removeAll() { frames.removeAll() }
}
private var audioFrames = PcmFrames()
private var audioFailure: Int32 = 0
private var audioEngineID: UInt32 = 0
private var audioEngine: AVAudioEngine?

@_cdecl("vandra_audio_start")
func audioStart(_ id: UInt32) -> Int32 {
    let ready = DispatchSemaphore(value: 0)
    var result: Int32 = 3
    audioLock.lock()
    guard audioID == 0 else { audioLock.unlock(); return 4 }
    audioID = id
    audioFailure = 0
    audioFrames.removeAll()
    audioLock.unlock()
    AVCaptureDevice.requestAccess(for: .audio) { allowed in
        DispatchQueue.main.async {
            audioLock.lock()
            let current = audioID == id
            audioLock.unlock()
            guard current else { ready.signal(); return }
            guard allowed else { result = 1; ready.signal(); return }
            audioEngine?.stop()
            audioEngine?.inputNode.removeTap(onBus: 0)
            audioEngine = nil
            let engine = AVAudioEngine()
            let input = engine.inputNode
            let source = input.outputFormat(forBus: 0)
            guard source.sampleRate > 0, source.channelCount > 0,
                  let format = AVAudioFormat(commonFormat: .pcmFormatInt16, sampleRate: 16000, channels: 1, interleaved: true),
                  let converter = AVAudioConverter(from: source, to: format) else {
                result = 2; ready.signal(); return
            }
            input.installTap(onBus: 0, bufferSize: 1024, format: source) { buffer, _ in
                guard let converted = AVAudioPCMBuffer(pcmFormat: format, frameCapacity: 4096) else { return }
                var supplied = false
                var error: NSError?
                converter.convert(to: converted, error: &error) { _, status in
                    if supplied { status.pointee = .noDataNow; return nil }
                    supplied = true
                    status.pointee = .haveData
                    return buffer
                }
                audioLock.lock()
                defer { audioLock.unlock() }
                guard audioID == id, audioFailure == 0 else { return }
                guard error == nil, converted.frameLength <= 4096 else {
                    audioFailure = 5; return
                }
                if converted.frameLength > 0, let samples = converted.int16ChannelData?[0] {
                    if !audioFrames.append(Data(bytes: samples, count: Int(converted.frameLength) * 2)) { audioFailure = 5 }
                }
            }
            do {
                try engine.start()
                audioEngine = engine
                audioEngineID = id
                DispatchQueue.main.asyncAfter(deadline: .now() + 120) { audioStop(id) }
                result = 0
            } catch {
                input.removeTap(onBus: 0)
                result = 2
            }
            ready.signal()
        }
    }
    if ready.wait(timeout: .now() + 30) == .timedOut { audioStop(id); return 3 }
    if result != 0 { audioStop(id) }
    return result
}

@_cdecl("vandra_audio_next")
func audioNext(_ id: UInt32, _ reply: @convention(c) (UnsafePointer<CChar>?, Int32) -> Void) {
    audioLock.lock()
    guard audioID == id else { audioLock.unlock(); reply(nil, 4); return }
    let error = audioFailure
    let frame = audioFrames.take()
    audioLock.unlock()
    if error != 0 { reply(nil, error); return }
    if let frame { frame.base64EncodedString().withCString { reply($0, 0) } }
    else { reply(nil, 0) }
}

@_cdecl("vandra_audio_stop")
func audioStop(_ id: UInt32) {
    audioLock.lock()
    guard audioID == id else { audioLock.unlock(); return }
    audioID = 0
    audioFrames.removeAll()
    audioLock.unlock()
    DispatchQueue.main.async {
        guard audioEngineID == id else { return }
        audioEngine?.stop()
        audioEngine?.inputNode.removeTap(onBus: 0)
        audioEngine = nil
        audioEngineID = 0
    }
}

@_cdecl("vandra_audio_finish")
func audioFinish(_ id: UInt32) {
    DispatchQueue.main.sync {
        audioLock.lock()
        let current = audioID == id
        audioLock.unlock()
        guard current else { return }
        audioEngine?.stop()
        audioEngine?.inputNode.removeTap(onBus: 0)
        audioEngine = nil
        audioEngineID = 0
    }
}
