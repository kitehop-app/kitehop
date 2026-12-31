export type Clip={kind:'text'|'png',data:string}
const maxText=1024*1024, maxPng=4*maxText

export function pack(kind:Clip['kind'],bytes:Uint8Array):Clip{
  if(!bytes.length)throw Error('relay_invalid')
  if(bytes.length>(kind==='text'?maxText:maxPng))throw Error('relay_large')
  let raw=''
  for(let i=0;i<bytes.length;i+=8192)raw+=String.fromCharCode(...bytes.subarray(i,i+8192))
  return {kind,data:btoa(raw)}
}
export function unpack(clip:Clip){
  if(!clip || !['text','png'].includes(clip.kind)||typeof clip.data!=='string'||!clip.data)throw Error('relay_invalid')
  if(clip.data.length>4*Math.ceil(maxPng/3))throw Error('relay_large')
  const raw=atob(clip.data)
  if(raw.length>(clip.kind==='text'?maxText:maxPng))throw Error('relay_large')
  return Uint8Array.from(raw,ch=>ch.charCodeAt(0))
}
export function textFits(text:string){
  // A UTF-16 code unit needs at most three UTF-8 bytes.
  return text.length<=maxText/3||text.length<=maxText&&new TextEncoder().encode(text).length<=maxText
}
export function packText(text:string){
  if(text.length>maxText)throw Error('relay_large')
  return pack('text',new TextEncoder().encode(text))
}
export async function packImage(image:Blob,signal?:AbortSignal){
  signal?.throwIfAborted()
  if(image.size>maxPng)throw Error('relay_large')
  if(image.type!=='image/png')throw Error('relay_invalid')
  const bytes=await image.arrayBuffer()
  signal?.throwIfAborted()
  return pack('png',new Uint8Array(bytes))
}

// Called only by a click in the send dialog. Neither polling nor a paste
// in the message composer should ever trigger a clipboard read.
export async function readClipboard(signal?:AbortSignal){
  signal?.throwIfAborted()
  if(navigator.clipboard?.read){
    const items=await navigator.clipboard.read()
    signal?.throwIfAborted()
    const images=items.filter(item=>item.types.includes('image/png'))
    if(images.length>1)throw Error('relay_invalid')
    if(images.length===1)return packImage(await images[0].getType('image/png'),signal)
    const item=items.find(item=>item.types.includes('text/plain'))
    if(!item)throw Error('relay_invalid')
    const blob=await item.getType('text/plain')
    signal?.throwIfAborted()
    if(blob.size>maxText)throw Error('relay_large')
    const text=await blob.text()
    signal?.throwIfAborted()
    return packText(text)
  }
  if(navigator.clipboard?.readText){
    const text=await navigator.clipboard.readText()
    signal?.throwIfAborted()
    return packText(text)
  }
  throw Error('relay_clipboard')
}

// The paste event's DataTransfer is only readable during dispatch.
export async function fromPaste(data:DataTransfer,signal?:AbortSignal):Promise<Clip>{
  if(data.files.length>1)throw Error('relay_invalid')
  if(data.files.length===1)return packImage(data.files[0],signal)
  // Some WebViews expose several representations but no FileList.
  const files=Array.from(data.items).filter(i=>i.kind==='file')
  if(files.length){
    const png=files.map(i=>i.getAsFile()).filter(f=>f?.type==='image/png')
    if(png.length!==1||!png[0])throw Error('relay_invalid')
    return packImage(png[0],signal)
  }
  return packText(data.getData('text/plain'))
}

export async function contents(clip:Clip){
  const bytes=unpack(clip)
  if(clip.kind==='text')return new TextDecoder('utf-8',{fatal:true}).decode(bytes)
  const blob=new Blob([bytes],{type:'image/png'})
  // The transport checks dimensions and bounds. Reject incomplete or
  // undecodable images before they reach a native clipboard.
  const bitmap=await createImageBitmap(blob)
  bitmap.close()
  return blob
}

export function writeClipboard(value:string|Blob){
  if(typeof value==='string')return navigator.clipboard.writeText(value)
  return navigator.clipboard.write([new ClipboardItem({'image/png':value})])
}
