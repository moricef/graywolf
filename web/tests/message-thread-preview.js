import '../src/app.css';
import { mount } from 'svelte';
import MessageThreadPreview from './MessageThreadPreview.svelte';
mount(MessageThreadPreview, {target: document.getElementById('app')});
