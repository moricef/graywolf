import '../src/app.css';
import { mount } from 'svelte';
import MessagesSettings from '../src/routes/MessagesSettings.svelte';
mount(MessagesSettings, {target: document.getElementById('app')});
