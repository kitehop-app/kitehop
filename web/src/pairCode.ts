const prefix='kitehop:pair:1:'

export function scannedDigits(value:string) {
  if(!value.startsWith(prefix))return
  const code=value.slice(prefix.length)
  if(code.length===6 && /^[0-9]{6}$/.test(code))return code
}

export function opticalCode(digits:string) {
  if(scannedDigits(prefix+digits)!==digits)throw Error('input')
  return prefix+digits
}
