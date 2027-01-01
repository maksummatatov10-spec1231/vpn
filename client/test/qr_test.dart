import 'package:flutter_test/flutter_test.dart';
import 'package:image/image.dart' as im;
import 'package:orbit_vpn/qr.dart';
import 'package:zxing2/qrcode.dart';

void main() {
  test('Reads a synthetic subscription code without going online', () {
    const value = 'https://example.test/subscription';
    final modules = Encoder.encode(value, ErrorCorrectionLevel.h).matrix!;
    const scale = 6;
    final image = im.Image(width: (modules.width + 8) * scale, height: (modules.height + 8) * scale);
    im.fill(image, color: im.ColorRgb8(255, 255, 255));
    for (var y = 0; y < modules.height; y++) {
      for (var x = 0; x < modules.width; x++) {
        if (modules.get(x, y) != 1) continue;
        final px = (x + 4) * scale, py = (y + 4) * scale;
        im.fillRect(image, x1: px, y1: py, x2: px + scale - 1, y2: py + scale - 1, color: im.ColorRgb8(0, 0, 0));
      }
    }
    expect(decodeQr(im.encodePng(image)), value);
  });
}
