/** Deliberately restricted Markdown preview. */
export function renderNelviMarkdown(source:string):string{
  // Deliberately restricted, escaped Markdown preview. Untrusted HTML and image URLs
  // are never interpolated as markup or fetched during a private file preview.
  const escape=(value:string)=>value.replace(/&/g,'&amp;').replace(/</g,'&lt;').replace(/>/g,'&gt;').replace(/"/g,'&quot;').replace(/'/g,'&#39;');
  const inline=(value:string):string=>{
    let escaped=escape(value);
    // Convert images into textual references: external requests leak private viewing activity,
    // and relative image paths cannot be resolved against a file ID without Core access.
    escaped=escaped.replace(/!\[([^\]]*)\]\(([^)]+)\)/g,(_match,alt:string)=>`<span class="nx-markdown-image-reference" role="note">[Bild: ${alt||'ohne Beschreibung'}]</span>`);
    escaped=escaped.replace(/\[([^\]]+)\]\((https?:\/\/[^\s)]+|mailto:[^\s)]+)\)/g,(_match,label:string,url:string)=>`<a href="${url}" target="_blank" rel="noopener noreferrer">${label}</a>`);
    return escaped.replace(/`([^`]+)`/g,'<code>$1</code>')
      .replace(/\*\*([^*]+)\*\*/g,'<strong>$1</strong>')
      .replace(/(^|[^*])\*([^*]+)\*/g,'$1<em>$2</em>')
      .replace(/~~([^~]+)~~/g,'<del>$1</del>');
  };
  const lines=source.replace(/\r\n?/g,'\n').split('\n');
  const tableCells=(line:string)=>line.trim().replace(/^\|/,'').replace(/\|$/,'').split(/(?<!\\)\|/).map(v=>v.trim().replace(/\\\|/g,'|'));
  const tableSeparator=(line:string)=>{
    const cells=tableCells(line);
    return cells.length>0&&cells.every(v=>/^:?-{3,}:?$/.test(v));
  };
  let html='';let paragraph:string[]=[];let list:'ul'|'ol'|''='';let inCode=false;let code:string[]=[];
  const closeList=()=>{if(list){html+=`</${list}>`;list='';}};
  const flushParagraph=()=>{if(paragraph.length){closeList();html+=`<p>${inline(paragraph.join(' '))}</p>`;paragraph=[];}};
  const isTable=(index:number)=>index+1<lines.length&&lines[index].includes('|')&&tableSeparator(lines[index+1]);
  for(let i=0;i<lines.length;i++){
    const line=lines[i];
    if(/^\s*(```|~~~)/.test(line)){
      flushParagraph();closeList();
      if(inCode){html+=`<pre><code>${code.map(escape).join('\n')}</code></pre>`;code=[];inCode=false;}
      else inCode=true;
      continue;
    }
    if(inCode){code.push(line);continue;}
    if(!line.trim()){flushParagraph();closeList();continue;}
    if(isTable(i)){
      flushParagraph();closeList();
      const header=tableCells(line), alignments=tableCells(lines[i+1]);i++;
      const align=(position:number)=>{
        const value=alignments[position]||'';
        return value.startsWith(':')&&value.endsWith(':')?' style="text-align:center"':value.endsWith(':')?' style="text-align:right"':'';
      };
      html+='<div class="nx-markdown-table-scroll"><table><thead><tr>';
      header.forEach((cell,j)=>{html+=`<th${align(j)}>${inline(cell)}</th>`;});
      html+='</tr></thead><tbody>';
      while(i+1<lines.length&&lines[i+1].trim()&&lines[i+1].includes('|')){
        const row=tableCells(lines[++i]);html+='<tr>';
        header.forEach((_,j)=>{html+=`<td${align(j)}>${inline(row[j]||'')}</td>`;});
        html+='</tr>';
      }
      html+='</tbody></table></div>';continue;
    }
    const heading=line.match(/^(#{1,6})\s+(.+)$/);
    if(heading){flushParagraph();closeList();const level=heading[1].length;html+=`<h${level}>${inline(heading[2])}</h${level}>`;continue;}
    if(/^\s*(---+|\*\*\*+)\s*$/.test(line)){flushParagraph();closeList();html+='<hr>';continue;}
    const bullet=line.match(/^\s*[-*+]\s+(.+)$/),ordered=line.match(/^\s*\d+[.)]\s+(.+)$/);
    if(bullet||ordered){flushParagraph();const next=bullet?'ul':'ol';if(list!==next){closeList();list=next;html+=`<${list}>`;}html+=`<li>${inline((bullet||ordered)![1])}</li>`;continue;}
    if(/^\s*>/.test(line)){
      flushParagraph();closeList();const quoted:string[]=[];
      do{quoted.push(lines[i].replace(/^\s*>\s?/,'').trim());}
      while(i+1<lines.length&&/^\s*>/.test(lines[i+1])&&++i);
      html+=`<blockquote>${inline(quoted.join(' '))}</blockquote>`;continue;
    }
    paragraph.push(line.trim());
  }
  if(inCode)html+=`<pre><code>${code.map(escape).join('\n')}</code></pre>`;
  flushParagraph();closeList();return html;
}
