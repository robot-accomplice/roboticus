// roboticus-speech: a first-party helper over the macOS on-device speech
// recognizer (SFSpeechRecognizer). The Go backend shells out to this binary the
// same way it shells out to /usr/bin/say for text-to-speech.
//
// Two subcommands:
//   status                       - report authorization + on-device availability
//                                  WITHOUT triggering the OS permission dialog.
//   transcribe --locale <bcp47> <audiofile>
//                                - transcribe a file strictly on-device.
//
// All success output is exactly one JSON object on stdout with exit 0. All
// failures print one JSON error object on stderr and exit non-zero.

import Foundation
import Speech

// recognitionTimeoutSeconds bounds one transcription's wait for the recognizer's final result, so a
// stalled on-device recognition fails loud instead of hanging. The Go backend also imposes its own
// exec deadline; this is the helper's own floor so a direct invocation is bounded too.
let recognitionTimeoutSeconds: TimeInterval = 60

// Default locale used when --locale is not supplied.
let defaultLocale = "en-US"

// Emit a JSON object to the given stream. Uses sorted keys for stable output.
func emitJSON(_ object: [String: Any], to stream: FileHandle) {
    guard let data = try? JSONSerialization.data(
        withJSONObject: object,
        options: [.sortedKeys]
    ) else {
        // JSONSerialization can only fail on non-serializable input; the values
        // built here are always strings/bools, so this path is defensive.
        FileHandle.standardError.write(Data(
            "{\"error\":\"failed to serialize JSON output\",\"reason\":\"internal\"}\n".utf8
        ))
        exit(1)
    }
    stream.write(data)
    stream.write(Data("\n".utf8))
}

func emitError(_ message: String, reason: String) -> Never {
    emitJSON(["error": message, "reason": reason], to: FileHandle.standardError)
    exit(1)
}

// Map SFSpeechRecognizerAuthorizationStatus to the wire strings in the contract.
func authorizationString(_ status: SFSpeechRecognizerAuthorizationStatus) -> String {
    switch status {
    case .authorized: return "authorized"
    case .denied: return "denied"
    case .restricted: return "restricted"
    case .notDetermined: return "not_determined"
    @unknown default: return "not_determined"
    }
}

// Parse "--locale <bcp47>" out of an argument list, returning the value (or the
// default) and the remaining positional arguments.
func extractLocale(_ args: [String]) -> (locale: String, rest: [String]) {
    var locale = defaultLocale
    var rest: [String] = []
    var index = 0
    while index < args.count {
        if args[index] == "--locale" {
            guard index + 1 < args.count else {
                emitError("--locale requires a BCP-47 value", reason: "bad_arguments")
            }
            locale = args[index + 1]
            index += 2
            continue
        }
        rest.append(args[index])
        index += 1
    }
    return (locale, rest)
}

// status: silent probe of authorization + on-device availability. This path must
// NEVER call requestAuthorization, which is what shows the TCC dialog.
func runStatus(_ args: [String]) -> Never {
    let (locale, _) = extractLocale(args)
    let status = SFSpeechRecognizer.authorizationStatus()
    let recognizer = SFSpeechRecognizer(locale: Locale(identifier: locale))
    let onDevice = recognizer?.supportsOnDeviceRecognition ?? false
    emitJSON([
        "authorization": authorizationString(status),
        "on_device_available": onDevice,
        "locale": locale,
    ], to: FileHandle.standardOutput)
    exit(0)
}

// transcribe: request authorization (the prompt is allowed here), then run a
// strictly on-device recognition of the file and print the transcript.
func runTranscribe(_ args: [String]) -> Never {
    let (locale, positionals) = extractLocale(args)
    guard let audioPath = positionals.first else {
        emitError("transcribe requires an audio file path", reason: "bad_arguments")
    }
    let audioURL = URL(fileURLWithPath: audioPath)
    guard FileManager.default.fileExists(atPath: audioURL.path) else {
        emitError("audio file not found: \(audioPath)", reason: "file_not_found")
    }

    guard let recognizer = SFSpeechRecognizer(locale: Locale(identifier: locale)) else {
        emitError("no recognizer for locale: \(locale)", reason: "unsupported_locale")
    }

    // Authorization is async/callback-based; block on it. This is the only place
    // the TCC dialog is allowed to appear.
    let authSemaphore = DispatchSemaphore(value: 0)
    var authStatus: SFSpeechRecognizerAuthorizationStatus = .notDetermined
    SFSpeechRecognizer.requestAuthorization { status in
        authStatus = status
        authSemaphore.signal()
    }
    authSemaphore.wait()

    guard authStatus == .authorized else {
        emitError(
            "speech recognition not authorized: \(authorizationString(authStatus))",
            reason: "not_authorized"
        )
    }

    // Hard transparency guarantee: never fall back to Apple's servers. If the
    // recognizer cannot run on-device for this locale, fail loud.
    guard recognizer.supportsOnDeviceRecognition else {
        emitError(
            "on-device recognition unavailable for locale: \(locale)",
            reason: "on_device_unavailable"
        )
    }

    let request = SFSpeechURLRecognitionRequest(url: audioURL)
    request.requiresOnDeviceRecognition = true
    request.shouldReportPartialResults = false

    // Recognition is callback-based, and SFSpeechRecognizer delivers its result handler on the main
    // queue - so blocking the main thread on a semaphore would DEADLOCK: the handler that would
    // release us can never run. Pump the main run loop instead, until the handler reports done or a
    // bounded deadline elapses. The deadline also means a stalled recognition fails loud rather than
    // hanging forever. recogDone/finalResult/recogError are touched only on the main thread (the
    // handler and this loop both run there), so no synchronization is needed.
    var recogDone = false
    var finalResult: SFSpeechRecognitionResult?
    var recogError: Error?
    let task = recognizer.recognitionTask(with: request) { result, error in
        if let error = error {
            recogError = error
            recogDone = true
            return
        }
        guard let result = result else { return }
        if result.isFinal {
            finalResult = result
            recogDone = true
        }
    }
    let recogDeadline = Date(timeIntervalSinceNow: recognitionTimeoutSeconds)
    while !recogDone {
        if Date() >= recogDeadline {
            task.cancel()
            emitError(
                "recognition did not complete within \(Int(recognitionTimeoutSeconds))s",
                reason: "timeout"
            )
        }
        RunLoop.current.run(mode: .default, before: Date(timeIntervalSinceNow: 0.1))
    }
    // Keep the task referenced until completion so it is not deallocated early.
    _ = task

    if let recogError = recogError {
        emitError(
            "recognition failed: \(recogError.localizedDescription)",
            reason: "decode_failed"
        )
    }
    guard let finalResult = finalResult else {
        emitError("recognition produced no result", reason: "decode_failed")
    }

    emitJSON([
        "text": finalResult.bestTranscription.formattedString,
        "engine": "macos-speech",
        "recognizer": "SFSpeechRecognizer",
        "on_device": true,
        "locale": locale,
    ], to: FileHandle.standardOutput)
    exit(0)
}

let arguments = Array(CommandLine.arguments.dropFirst())
guard let subcommand = arguments.first else {
    emitError("usage: roboticus-speech <status|transcribe> [args]", reason: "bad_arguments")
}
let subArgs = Array(arguments.dropFirst())
switch subcommand {
case "status":
    runStatus(subArgs)
case "transcribe":
    runTranscribe(subArgs)
default:
    emitError("unknown subcommand: \(subcommand)", reason: "bad_arguments")
}
