/** Public pages in the form the Core publishes. Browser fixtures only: no Core
 * publication, and no substitute for the authorization tests.
 */
import assert from 'node:assert/strict';

export const E2E_PATH = '/';
export function publicFixture(revision = 'first') {
  assert.ok(['first','updated'].includes(revision), 'unknown fixture revision');
  return {
    siteName: 'Nelvi E2E', path: E2E_PATH, title: revision === 'first' ? 'Browserprobe' : 'Seite aktualisiert',
    navigation: [{path:'/',title:'Start'}],
    theme: {background:'#f8f9fc',surface:'#ffffff',text:'#18253c',accent:'#2459b5',font:'system',spacing:'normal',tokens:{contentWidth:'standard',textScale:'normal',cornerStyle:'soft',sectionGap:'normal',gridCollapse:'tablet'}},
    templates: {registry:{}},
    document: {version:3,
      logic: {state:{count:0,shown:false,visitor:'',submitted:false},actions:{
        increase:[{type:'increment',key:'count',amount:1}],
        toggleInfo:[{type:'toggle',key:'shown'}],
        submitLocal:[{type:'set',key:'submitted',value:true}],
        resetAll:[{type:'reset',key:'count'},{type:'reset',key:'shown'},{type:'reset',key:'visitor'},{type:'reset',key:'submitted'}]
      }},
      nodes: [
        {type:'section',template:'section.wide',children:[
          {type:'heading',template:'heading.hero',level:1,text:revision==='first'?'Browserprobe':'Seite aktualisiert'},
          {type:'text',text:'Zähler: ',stateKey:'count'},
          {type:'button',template:'button.primary',label:'Erhöhen',action:'increase'},
          {type:'button',template:'button.secondary',label:'Zurücksetzen',action:'resetAll'},
          {type:'button',template:'button.secondary',label:'Mehr anzeigen',action:'toggleInfo'},
          {type:'text',text:'Sichtbarer Hinweis',visibleWhen:'shown'}
        ]},
        {type:'layout',template:'layout.grid',columns:2,gap:'normal',children:[
          {type:'card',children:[{type:'heading',level:2,text:'Card Links'},{type:'text',text:'Linker Inhalt'}]},
          {type:'container',tone:'muted',children:[{type:'heading',level:2,text:'Card Rechts'},{type:'divider'},{type:'text',text:'Rechter Inhalt'}]}
        ]},
        {type:'form',template:'form.local',label:'Lokal bestätigen',action:'submitLocal',children:[
          {type:'input',template:'input.default',stateKey:'visitor',inputKind:'text',label:'Dein Name',required:true}
        ]},
        {type:'text',text:'Lokale Bestätigung',visibleWhen:'submitted'},
        {type:'public-collection',publicTitle:'Öffentliche Inhalte',publicLayout:'cards',publicItems:[{title:'Eintrag A',summary:'Beispieldatensatz',href:'/detail/eintrag-a'},{title:'Eintrag B',summary:'Noch ein Eintrag'}]},
        {type:'submission-form',submissionForm:{kind:'contact',title:'Kontaktformular',submitLabel:'Nachricht senden',fields:[{key:'email',label:'E-Mail',kind:'email',required:true},{key:'message',label:'Nachricht',kind:'textarea',required:true}]}},
        {type:'image',src:'https://example.invalid/fixture-image.png',alt:'Dekoratives Testbild',caption:'Bildunterschrift',aspect:'wide'},
        {type:'link',label:'Kontakt',href:'/kontakt'}
      ]
    }
  };
}
export function validatePublicFixture(fixture) {
  assert.equal(fixture.path,'/');
  assert.equal(fixture.document.version,3);
  assert.ok(fixture.document.nodes.some(n=>n.type==='form'));
  assert.ok(fixture.document.nodes.some(n=>n.type==='submission-form'));
  assert.ok(fixture.document.nodes.some(n=>n.type==='public-collection'));
  assert.ok(fixture.document.nodes.some(n=>n.type==='layout'));
  assert.ok(!JSON.stringify(fixture).includes('appId'), 'public fixture must not disclose private app IDs');
  return true;
}
