// stdin {code, files, lines}; stdout {files, err}. The workspace functions behave as the real ones do.
const vm=require('vm');const {code,files,lines:both,writeLines}=JSON.parse(require('fs').readFileSync(0,'utf8'));
const text=(fn,what,t)=>{const lines=both||writeLines&&fn==='writeFile';
  if(lines){if(!Array.isArray(t)||t.some(l=>typeof l!=='string'))throw new Error(`${fn}: ${what} must be an array of lines (strings)`);
    const i=t.findIndex(l=>/[\r\n]/.test(l));if(i>=0)throw new Error(`${fn}: entry ${i} of ${what} holds a line break. One entry is one line; for the two characters write \\\\n`);return t.join('\n')}
  if(typeof t!=='string')throw new Error(`${fn}: ${what} must be a string`);return t};
const nl=t=>(both||writeLines)&&t&&!t.endsWith('\n')?t+'\n':t;
const env={writeFile:(p,t)=>{files[p]=nl(text('writeFile','the content',t));return true},
 editFile:(p,f,r,o)=>{f=text('editFile','the text to find',f);r=text('editFile','the replacement',r);if(!(p in files))throw new Error('editFile: no such file '+p);if(!f)throw new Error('editFile: the text to find must not be empty');
  const n=files[p].split(f).length-1;if(!n)throw new Error(`editFile: ${p} does not contain that text`);if(n>1&&!(o&&o.all))throw new Error(`editFile: that text appears ${n} times in ${p}`);files[p]=files[p].split(f).join(r);return n},
 readFile:p=>{if(!(p in files))throw new Error('readFile: no such file');return files[p]},readFiles:a=>Object.fromEntries(a.map(p=>[p,files[p]||''])),exec:()=>({code:0,stdout:'',stderr:'',timedOut:false}),
 listDir:()=>[],glob:()=>Object.keys(files),grep:()=>[],log(){},note(){},answer(){},state:{},console:{log(){}},require:()=>new Proxy({},{get:()=>()=>({})})};
let err='';const w='(function(){\n'+code+'\n})()';
try{new vm.Script(w)}catch(e){err='SyntaxError: '+e.message}
if(!err)try{vm.runInNewContext(w,env,{timeout:3000})}catch(e){err=String(e&&e.message||e)}
console.log(JSON.stringify({files,err}));
