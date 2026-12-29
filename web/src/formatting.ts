import {Marked,type MarkedToken,type Token,type Tokens} from 'marked'

export type Equation = {type:'equation',raw:string,tex:string,display:boolean}
export type MessageToken = MarkedToken | Equation

// Keep shorthand local to one render. KaTeX may modify its macro table.
export function equationMacros() {
  return {'\\eq':'='}
}

// The inline lexer consumes complete code spans and escapes before it reaches
// a delimiter inside them. Never scan or rewrite the whole message first.
function equation(src:string):Equation|undefined {
  const pair=src.slice(0,2)
  const close=pair==='$$'?'$$':pair==='\\['?'\\]':pair==='\\('?'\\)':src[0]==='$'?'$':''
  if(!close || close==='$' && /\s/.test(src[1]))return
  const display=close==='$$'||close==='\\]'
  for(let i=close.length;i<src.length&&i<=1024;i++){
    if(src.startsWith(close,i)){
      const tex=src.slice(close.length,i)
      if(!tex.trim())return
      if(close==='$'){
        const next=src[i+1]||''
        if(/\s/.test(src[i-1]) || /[\d$]/.test(next))return
        // Leave the next opener intact in "$5 ($x$)", "$5，结果是$x$"
        // and shell paths such as "$HOME/$USER".
        const afterPrice=/^\d/.test(tex)&&/[，。；！？\p{Script=Han}]$/u.test(tex)
        if((afterPrice||/[(/:（：]$/.test(tex)) && /[a-zA-Z\\(]/.test(next))return
      }
      return {type:'equation',tex,raw:src.slice(0,i+close.length),display}
    }
    if(src[i]==='\u0060' || !display && src[i]==='\n')return
    if(src[i]==='\\')i++
  }
}

const markdown=new Marked({gfm:true,breaks:true,extensions:[{
  // Consume complete display blocks before a blank line or a leading
  // minus sign inside the expression can start a new Markdown block.
  name:'displayEquation',level:'block',
  start:source=>source.search(/\n(?=\$\$|\\\[)/),
  tokenizer(source){
    if(!source.startsWith('$$')&&!source.startsWith('\\['))return
    const token=equation(source)
    if(token && /^[ \t]*(?:\n|$)/.test(source.slice(token.raw.length)))return token
  },
},{
  name:'equation',level:'inline',
  start:source=>source.search(/\$|\\[[(]/),
  tokenizer:source=>equation(source),
}]})

// Bound the work for every visible message. Fall back to the original text
// rather than clipping a table or displaying partially parsed markup.
export function messageTokens(text:string):Token[]|undefined {
  if(text.length>16384)return
  // Only accept standalone Greek symbols and equality in bare brackets.
  // Other commands can be regex character classes or render as whitespace.
  const short=/^\[(\\(?:eq|alpha|beta|gamma|delta|epsilon|zeta|eta|theta|iota|kappa|lambda|mu|nu|xi|omicron|pi|rho|sigma|tau|upsilon|phi|chi|psi|omega|Gamma|Delta|Theta|Lambda|Xi|Pi|Sigma|Upsilon|Phi|Psi|Omega))\]$/.exec(text)
  if(short)return [{type:'equation',raw:text,tex:short[1],display:true}]
  // A very wide table can cause the lexer to pad each short row to its width.
  const lines=text.split('\n')
  if(lines.length>512||lines.some(line=>line.split('|').length>35))return
  let budget=1024,formulas=24
  function check(tokens:Token[],depth:number):boolean {
    if(depth>20)return false
    for(const token of tokens){
      if(--budget<0)return false
      if(token.type==='equation' && --formulas<0)return false
      if(token.type==='table'){
        const table=token as Tokens.Table
        for(const row of [table.header,...table.rows]){
          if(row.some(cell=>--budget<0||!check(cell.tokens,depth+1)))return false
        }
      }else if(token.type==='list'){
        if(!check(token.items,depth+1))return false
      }else if('tokens' in token && token.tokens && !check(token.tokens,depth+1))return false
    }
    return true
  }
  try {
    const tokens=markdown.lexer(text)
    return check(tokens,0)?tokens:undefined
  }catch{
    return
  }
}
