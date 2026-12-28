import { attachLivePeer, detachLivePeer } from '../utils/live'

// One page, one socket. The relay in server/utils/live.ts carries the API's feed
// to every socket this process holds, so only the API is polled, never the
// browser.
export default defineWebSocketHandler({
  open(peer) {
    attachLivePeer(peer)
  },
  close(peer) {
    detachLivePeer(peer)
  },
  error(peer) {
    detachLivePeer(peer)
  },
})
