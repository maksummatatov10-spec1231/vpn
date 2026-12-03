import 'dart:typed_data';
import 'package:image/image.dart' as im;
import 'package:zxing2/qrcode.dart';

String decodeQr(Uint8List bytes) {
  final image = im.decodeImage(bytes);
  if (image == null || image.width * image.height > 18000000) {
    throw const FormatException('Не удалось открыть изображение QR.');
  }
  final resized = image.width > 1400 || image.height > 1400
      ? im.copyResize(image, width: image.width >= image.height ? 1400 : null, height: image.height > image.width ? 1400 : null)
      : image;
  final pixels = Int32List(resized.width * resized.height);
  for (final p in resized) {
    pixels[p.y * resized.width + p.x] = (p.r.toInt() << 16) | (p.g.toInt() << 8) | p.b.toInt();
  }
  try {
    final source = RGBLuminanceSource(resized.width, resized.height, pixels);
    return QRCodeReader().decode(BinaryBitmap(HybridBinarizer(source))).text;
  } catch (_) { throw const FormatException('QR не распознан. Попробуйте чёткое изображение без логотипа или вставьте ссылку.'); }
}
