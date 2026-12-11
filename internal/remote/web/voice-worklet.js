// The microphone capture of the car mode (voice.js): each block of samples
// goes to the page, which keeps them until the recording ends.
class Capture extends AudioWorkletProcessor {
  process(inputs) {
    const ch = inputs[0] && inputs[0][0];
    if (ch && ch.length) this.port.postMessage(ch.slice(0));
    return true;
  }
}

registerProcessor('nmx-capture', Capture);
