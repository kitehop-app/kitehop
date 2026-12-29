import {createElement,Fragment,useLayoutEffect,useRef,type ReactNode} from 'react'
import type {Token,Tokens} from 'marked'
import {equationMacros,messageTokens,type Equation,type MessageToken} from './formatting'

type Render=typeof import('katex').render
let cachedRender:Render|undefined

function Formula({value:{raw,tex,display}}:{value:Equation}) {
  const host=useRef<HTMLSpanElement>(null)
  useLayoutEffect(()=>{
    const target=host.current!
    let live=true
    function show(render:Render){
      if(!live)return
      const box=document.createElement('span')
      let refused=false
      try{
        render(tex,box,{displayMode:display,output:'mathml',throwOnError:true,macros:equationMacros(),
          trust:()=>{refused=true;return false},strict:'ignore',maxExpand:128,maxSize:12})
      }catch{return} // Malformed TeX stays readable as source.
      const math=box.querySelector('math')
      if(refused||!math)return
      // Native selection must not include a second, hidden copy of the TeX.
      math.querySelector('annotation')?.remove()
      target.replaceChildren(math)
    }
    // Remounted virtual rows can be measured in their final layout.
    target.textContent=raw
    if(cachedRender)show(cachedRender)
    else void import('katex').then(({render})=>{
      cachedRender=render
      show(render)
    },()=>{/* Keep the source if the local chunk is unavailable. */})
    return ()=>{live=false}
  },[raw,tex,display])
  return <span className={display?'formula display':'formula'} dir="ltr" ref={host}/>
}

function cells(row:Tokens.TableCell[],tag:'th'|'td') {
  return row.map((cell,i)=>createElement(tag,{key:i,style:{textAlign:cell.align||'start'}},nodes(cell.tokens)))
}

// Interpret only known token types. HTML and image syntax stay text. Links
// are readable and selectable, with no navigation or remote resource loads.
function node(token:MessageToken):ReactNode {
  switch(token.type){
    case 'text':return token.tokens?nodes(token.tokens):token.text
    case 'escape':return token.text
    case 'br':return <br/>
    case 'space':return null
    case 'hr':return <hr/>
    case 'equation':return <Formula value={token}/>
    case 'paragraph':return <p>{nodes(token.tokens)}</p>
    case 'heading':return createElement('h'+token.depth,null,nodes(token.tokens))
    case 'strong':return <strong>{nodes(token.tokens)}</strong>
    case 'em':return <em>{nodes(token.tokens)}</em>
    case 'del':return <del>{nodes(token.tokens)}</del>
    case 'blockquote':return <blockquote>{nodes(token.tokens)}</blockquote>
    case 'codespan':return <code>{token.text}</code>
    case 'code':return <pre dir="ltr"><code>{token.text}</code></pre>
    case 'checkbox':return token.checked?'☑ ':'☐ '
    case 'list_item':return <li>{nodes(token.tokens)}</li>
    case 'list':return token.ordered?<ol start={Number(token.start)}>{nodes(token.items)}</ol>:<ul>{nodes(token.items)}</ul>
    case 'link':return <span className="link">{nodes(token.tokens)}{!token.autolink&&token.text!==token.href?' ('+token.href+')':''}</span>
    case 'table':return <div className="message-table"><table>
      <thead><tr>{cells(token.header,'th')}</tr></thead>
      <tbody>{token.rows.map((row,i)=><tr key={i}>{cells(row,'td')}</tr>)}</tbody>
    </table></div>
    default:return token.raw
  }
}

function nodes(tokens:Token[]) {
  return tokens.map((token,i)=><Fragment key={i}>{node(token as MessageToken)}</Fragment>)
}

export default function Formatted({text}:{text:string}) {
  const tokens=messageTokens(text)
  return tokens&&tokens.some(t=>t.type!=='space')?nodes(tokens):text
}
