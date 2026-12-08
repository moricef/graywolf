<script>
  import MessageThread from '../src/components/messages/MessageThread.svelte';
  const tactical = new URLSearchParams(location.search).get('kind') !== 'dm';
  const thread = {kind: tactical ? 'tactical' : 'dm', key:'NET', threadId: tactical ? 'tactical:NET' : 'dm:NET'};
  async function send(text, to) {
    await fetch('/api/test-send', {method:'POST', headers:{'Content-Type':'application/json'}, body:JSON.stringify({text,to})});
  }
</script>
<main><MessageThread {thread} onCompose={send} /></main>
<style>
  main { height: 100dvh; width: 100%; overflow: hidden; }
  :global(html), :global(body), :global(#app) { margin: 0; height: 100%; }
</style>
