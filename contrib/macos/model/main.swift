// deriba-model sends a request to Apple's on-device language model.
//
// It reads one JSON document from standard input and writes the response of the model as JSON. No data leaves
// the Mac. The exit status is 1 if the model is not available, for example because Apple Intelligence is
// turned off, and 2 if the request failed. The reason is printed to standard error.

import Foundation

#if canImport(FoundationModels)
import FoundationModels
#endif

struct Request: Decodable {
  let instructions: String
  let prompt: String
  /// The model can return only these values for "action" and "repair".
  let actions: [String]
  let repairs: [String]
}

func fail(_ reason: String, status: Int32 = 1) -> Never {
  FileHandle.standardError.write(Data((reason + "\n").utf8))
  exit(status)
}

#if canImport(FoundationModels)
@available(macOS 26.0, *)
func checkAvailability() {
  switch SystemLanguageModel.default.availability {
  case .available:
    return
  case .unavailable(.appleIntelligenceNotEnabled):
    fail("Apple Intelligence is turned off")
  case .unavailable(.deviceNotEligible):
    fail("this Mac does not support Apple Intelligence")
  case .unavailable(.modelNotReady):
    fail("macOS has not finished downloading the language model of Apple Intelligence")
  case .unavailable:
    fail("macOS reports that the language model of Apple Intelligence is not available")
  }
}

/// The schema limits "action" and "repair" to the values of the request, so that the model cannot invent a
/// repair.
@available(macOS 26.0, *)
func answer(_ request: Request) async throws -> String {
  let choice = DynamicGenerationSchema(name: "Choice", properties: [
    .init(name: "answer", description: "One or two short sentences for the person", schema: .init(type: String.self)),
    .init(name: "action", schema: .init(name: "Action", anyOf: request.actions)),
    .init(name: "repair", schema: .init(name: "Repair", anyOf: request.repairs)),
  ])
  let session = LanguageModelSession(instructions: request.instructions)
  let response = try await session.respond(
    to: request.prompt, schema: GenerationSchema(root: choice, dependencies: []), options: GenerationOptions(temperature: 0)
  )
  return response.content.jsonString
}
#endif

#if canImport(FoundationModels)
if #available(macOS 26.0, *) {
  checkAvailability()
  do {
    let request = try JSONDecoder().decode(Request.self, from: FileHandle.standardInput.readDataToEndOfFile())
    print(try await answer(request))
  } catch {
    fail("\(error)", status: 2)
  }
} else {
  fail("the language model of Apple Intelligence requires macOS 26 or later")
}
#else
fail("this program does not support Apple Intelligence, because it was built with an Xcode version before 26")
#endif
