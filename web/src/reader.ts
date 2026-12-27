import type {Client} from './api'
import {decode, extension, format, hexDump, imageMime, table, type Page} from './formats'

export interface Section {title?:string, text?:string, rows?:string[][]}
export interface DocumentView {sections:Section[],truncated?:boolean}
export type Preview =
  | {type:'image'|'audio'|'video', url:string}
  | {type:'pdf', pdf:import('pdfjs-dist').PDFDocumentProxy}
  | {type:'document'|'archive'|'sheet'|'slides'|'table'|'markdown'|'text'|'binary', doc:DocumentView}

const MiB=1024*1024

export async function imageURL({readPreview}:Client,file:Omit<Page,'mark'>, signal:AbortSignal) {
  const response=await readPreview(file.device,file.id,'bytes',signal)
  const blob=await response.blob()
  signal.throwIfAborted()
  const url=URL.createObjectURL(blob.slice(0,blob.size,imageMime(file.name)))
  signal.addEventListener('abort',()=>URL.revokeObjectURL(url),{once:true})
  return url
}

export async function load(api:Client,file:Page, signal:AbortSignal):Promise<Preview>{
  const {mediaURL,readPreview}=api
  const {device,id,name,size}=file
  const kind=format(name)
  if (!size) throw Error('empty')
  switch(kind){
    case 'audio': case 'video': return {type:kind,url:await mediaURL(device,id,signal)}
    case 'image': return {type:kind,url:await imageURL(api,file,signal)}
    case 'pdf': {
      if (size>64*MiB) throw Error('too_large')
      const [{getDocument,GlobalWorkerOptions},worker,bytes]=await Promise.all([
        import('pdfjs-dist'), import('pdfjs-dist/build/pdf.worker.min.mjs?url'),
        readPreview(device,id,'bytes',signal).then(r=>r.arrayBuffer()),
      ])
      signal.throwIfAborted()
      GlobalWorkerOptions.workerSrc=worker.default
      const task=getDocument({data:bytes, enableXfa:false, useWorkerFetch:false, useWasm:false,
        disableFontFace:true, useSystemFonts:true, maxImageSize:24_000_000})
      const destroy=()=>{void task.destroy().catch(()=>{})}
      signal.addEventListener('abort',destroy,{once:true})
      try {
        return {type:'pdf',pdf:await task.promise}
      } catch(err) {
        signal.removeEventListener('abort',destroy)
        if(!signal.aborted)destroy()
        throw err
      }
    }
    case 'sheet': case 'document': case 'slides': case 'archive': {
      const doc:DocumentView=await (await readPreview(device,id,'document',signal)).json()
      if (!doc?.sections?.length) throw Error('empty')
      return {type:kind,doc}
    }
    default: {
      const limit=MiB
      const bytes=new Uint8Array(await (await readPreview(device,id,'bytes',signal,limit)).arrayBuffer())
      const text=decode(bytes,kind!=='other',size>limit)
      if (text===undefined) {
        return {type:'binary',doc:{sections:[{text:hexDump(bytes.subarray(0,4096))}],truncated:size>4096}}
      }
      if (kind==='table') {
        const parsed=table(text,extension(name)==='csv'?',':'\t')
        return {type:'table',doc:{sections:[{rows:parsed.rows}],truncated:parsed.truncated||size>limit}}
      }
      let display=text
      if (extension(name)==='json' && size<256*1024) {
        try {
          const pretty=JSON.stringify(JSON.parse(text),null,2)
          if (pretty.length<2*MiB) display=pretty
        } catch { /* Preserve partial and invalid documents as source. */ }
      }
      return {type:kind==='markdown'?'markdown':'text',doc:{sections:[{text:display}],truncated:size>limit}}
    }
  }
}
