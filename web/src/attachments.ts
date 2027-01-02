export type Draft = {text:string,files:File[],stopped?:boolean}

type Upload = (device:string,file:File,caption:string,signal:AbortSignal)=>Promise<void>

// Each acknowledgement represents one message. Keep the failed file and
// everything after it in the draft, without replaying the caption on retry.
export async function sendAttachments(device:string, draft:Draft, signal:AbortSignal,
  upload:Upload, confirmed:(remaining:Draft)=>void) {
  for (const [index,file] of draft.files.entries()) {
    signal.throwIfAborted()
    await upload(device,file,index===0?draft.text:'',signal)
    signal.throwIfAborted()
    confirmed({text:'',files:draft.files.slice(index+1)})
  }
}
