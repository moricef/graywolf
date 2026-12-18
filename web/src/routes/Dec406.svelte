<script>
  // 406 MHz beacons received from a dec406_scan decoder (-dec406-udp).
  import Dec406App from '@dec406/Dec406App.svelte';
</script>

<Dec406App apiBase="/api/dec406" useHash={false} />
